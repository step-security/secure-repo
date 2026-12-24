package workflow

import (
	"encoding/json"
	"log"
	"strings"

	"github.com/aws/aws-sdk-go/service/dynamodb/dynamodbiface"
	"github.com/step-security/secure-repo/remediation/workflow/hardenrunner"
	"github.com/step-security/secure-repo/remediation/workflow/maintainedactions"
	"github.com/step-security/secure-repo/remediation/workflow/permissions"
	"github.com/step-security/secure-repo/remediation/workflow/pin"
	"github.com/step-security/secure-repo/remediation/workflow/runnerlabel"
)

const (
	HardenRunnerActionPathWithTag = "step-security/harden-runner@v2"
	HardenRunnerActionPath        = "step-security/harden-runner"
	HardenRunnerActionName        = "Harden Runner"
)

func SecureWorkflow(queryStringParams map[string]string, inputYaml string, svc dynamodbiface.DynamoDBAPI, params ...interface{}) (*permissions.SecureWorkflowReponse, error) {
	pinActions, addHardenRunner, addPermissions, addProjectComment, replaceMaintainedActions, replaceRunnerLabels := true, true, true, true, false, false
	pinnedActions, addedHardenRunner, addedPermissions, replacedMaintainedActions, replacedRunnerLabels := false, false, false, false, false
	ignoreMissingKBs := false
	enableLogging := false
	addEmptyTopLevelPermissions := false
	skipHardenRunnerForContainers := false
	replaceActionByMajorTag := false
	skipImmutableReleaseTags := false
	exemptedActions, pinToImmutable, maintainedActionsMap, actionCommitMap, runnerLabelMap := []string{}, false, map[string]string{}, map[string]string{}, map[string]string{}
	hardenRunnerConfig := hardenrunner.HardenRunnerConfig{}

	// An immutable-release cache can be passed anywhere in params. It is matched
	// by type rather than position, so callers do not need placeholder values for
	// the positional params before it.
	var immutableReleaseCache *pin.ImmutableReleaseCache
	for _, param := range params {
		if v, ok := param.(*pin.ImmutableReleaseCache); ok {
			immutableReleaseCache = v
		}
	}

	if len(params) > 0 {
		if v, ok := params[0].([]string); ok {
			exemptedActions = v
		}
	}
	if len(params) > 1 {
		if v, ok := params[1].(bool); ok {
			pinToImmutable = v
		}
	}
	if len(params) > 2 {
		if v, ok := params[2].(map[string]string); ok {
			maintainedActionsMap = v
		}
	}
	if len(params) > 3 {
		if v, ok := params[3].(map[string]string); ok {
			actionCommitMap = v
		}
	}
	if len(params) > 4 {
		if v, ok := params[4].(map[string]string); ok {
			runnerLabelMap = v
		}
	}
	if len(params) > 5 {
		if v, ok := params[5].(hardenrunner.HardenRunnerConfig); ok {
			hardenRunnerConfig = v
		}
	}
	if queryStringParams["pinActions"] == "false" {
		pinActions = false
	}

	if queryStringParams["addHardenRunner"] == "false" {
		addHardenRunner = false
	}

	if queryStringParams["addPermissions"] == "false" {
		addPermissions = false
	}

	if queryStringParams["ignoreMissingKBs"] == "true" {
		ignoreMissingKBs = true
	}

	if queryStringParams["addProjectComment"] == "false" {
		addProjectComment = false
	}

	if len(maintainedActionsMap) > 0 {
		replaceMaintainedActions = true
	}

	if len(runnerLabelMap) > 0 {
		replaceRunnerLabels = true
	}

	if queryStringParams["enableLogging"] == "true" {
		enableLogging = true
	}

	if queryStringParams["addEmptyTopLevelPermissions"] == "true" {
		addEmptyTopLevelPermissions = true
	}

	if queryStringParams["skipHardenRunnerForContainers"] == "true" {
		skipHardenRunnerForContainers = true
	}

	// enableSecureRegistry adds secure-registry: true to the default
	// Harden-Runner step. Off unless asked for, so existing callers are unchanged.
	if queryStringParams["enableSecureRegistry"] == "true" {
		hardenRunnerConfig.SecureRegistry = true
	}

	if queryStringParams["replaceActionByMajorTag"] == "true" {
		replaceActionByMajorTag = true
	}
	// skipImmutableReleaseTags leaves action references whose tag belongs to an
	// immutable GitHub release unpinned. See pin.WithSkipImmutableReleaseTags.
	if queryStringParams["skipImmutableReleaseTags"] == "true" {
		skipImmutableReleaseTags = true
	}

	if enableLogging {
		// Log query parameters
		paramsJSON, _ := json.MarshalIndent(queryStringParams, "", "  ")
		log.Printf("SecureWorkflow called with query parameters: %s", paramsJSON)

		// Log input YAML (complete)
		log.Printf("Input YAML: %s", inputYaml)
	}

	secureWorkflowReponse := &permissions.SecureWorkflowReponse{FinalOutput: inputYaml, OriginalInput: inputYaml}
	var err error
	if addPermissions {
		if enableLogging {
			log.Printf("Adding job level permissions")
		}
		secureWorkflowReponse, err = permissions.AddJobLevelPermissions(secureWorkflowReponse.FinalOutput, addEmptyTopLevelPermissions)
		secureWorkflowReponse.OriginalInput = inputYaml
		if err != nil {
			if enableLogging {
				log.Printf("Error adding job level permissions: %v", err)
			}
			return nil, err
		} else {
			if !secureWorkflowReponse.HasErrors || permissions.ShouldAddWorkflowLevelPermissions(secureWorkflowReponse.JobErrors) {
				if enableLogging {
					log.Printf("Adding workflow level permissions")
				}
				secureWorkflowReponse.FinalOutput, err = permissions.AddWorkflowLevelPermissions(secureWorkflowReponse.FinalOutput, addProjectComment, addEmptyTopLevelPermissions)
				if err != nil {
					if enableLogging {
						log.Printf("Error adding workflow level permissions: %v", err)
					}
					secureWorkflowReponse.HasErrors = true
				} else {
					// reset the error
					// this is done because workflow perms have been added
					// only job errors were that perms already existed
					secureWorkflowReponse.HasErrors = false
				}
			}
			if len(secureWorkflowReponse.MissingActions) > 0 && !ignoreMissingKBs {
				if enableLogging {
					log.Printf("Storing missing actions: %v", secureWorkflowReponse.MissingActions)
				}
				StoreMissingActions(secureWorkflowReponse.MissingActions, svc)
			}
		}
		// if there are no errors, then we must have added perms
		// if there are already perms at workflow level, that is treated as an error condition
		addedPermissions = !secureWorkflowReponse.HasErrors
	}

	if replaceMaintainedActions {
		// Only take the stage's output on success — on error (e.g. a parse
		// failure returning "") keep the last good FinalOutput so a single
		// failing stage can never blank the workflow file.
		maintainedOutput, replaced, err := maintainedactions.ReplaceActions(secureWorkflowReponse.FinalOutput, maintainedActionsMap, replaceActionByMajorTag)
		if err != nil {
			log.Printf("Error replacing maintained actions: %v", err)
			secureWorkflowReponse.HasErrors = true
		} else {
			secureWorkflowReponse.FinalOutput = maintainedOutput
			replacedMaintainedActions = replaced
		}
	}

	if replaceRunnerLabels {
		if enableLogging {
			log.Printf("Replacing runner labels")
		}
		relabeledOutput, relabeled, err := runnerlabel.ReplaceRunnerLabels(secureWorkflowReponse.FinalOutput, runnerLabelMap)
		if err != nil {
			log.Printf("Error replacing runner labels: %v", err)
			secureWorkflowReponse.HasErrors = true
		} else {
			secureWorkflowReponse.FinalOutput = relabeledOutput
			replacedRunnerLabels = relabeled
		}
		if enableLogging {
			log.Printf("Replaced runner labels: %v", replacedRunnerLabels)
		}
	}

	if pinActions {
		if enableLogging {
			log.Printf("Pinning GitHub Actions")
		}
		pinnedAction, pinnedDocker := false, false
		secureWorkflowReponse.FinalOutput, pinnedAction, err = pin.PinActions(secureWorkflowReponse.FinalOutput, exemptedActions, pinToImmutable, actionCommitMap, pin.WithSkipImmutableReleaseTags(skipImmutableReleaseTags), pin.WithImmutableReleaseCache(immutableReleaseCache))
		if err != nil {
			if enableLogging {
				log.Printf("Error pinning actions: %v", err)
			}
			return secureWorkflowReponse, err
		}
		secureWorkflowReponse.FinalOutput, pinnedDocker, _ = pin.PinDocker(secureWorkflowReponse.FinalOutput)
		pinnedActions = pinnedAction || pinnedDocker
		if enableLogging {
			log.Printf("Pinned actions: %v, Pinned docker: %v", pinnedAction, pinnedDocker)
		}
	}

	if addHardenRunner {
		if enableLogging {
			log.Printf("Adding harden runner action")
		}
		// Always pin harden-runner unless exempted
		pinHardenRunner := true
		if pin.ActionExists(HardenRunnerActionPath, exemptedActions) {
			pinHardenRunner = false
			if enableLogging {
				log.Printf("Harden runner action is exempted from pinning")
			}
		}
		// Do not discard AddAction's error: a parse failure used to silently
		// blank FinalOutput here, wiping the customer's workflow file in the
		// generated PR. On error, keep the last good FinalOutput.
		hardenedOutput, added, err := hardenrunner.AddAction(secureWorkflowReponse.FinalOutput, hardenRunnerConfig, pinHardenRunner, pinToImmutable, skipHardenRunnerForContainers)
		if err != nil {
			log.Printf("Error adding harden runner action: %v", err)
			secureWorkflowReponse.HasErrors = true
		} else {
			secureWorkflowReponse.FinalOutput = hardenedOutput
			addedHardenRunner = added
		}
		if enableLogging {
			log.Printf("Added harden runner: %v", addedHardenRunner)
		}
	}

	// Backstop invariant: never return an empty FinalOutput for a non-empty
	// input — an empty result would be committed as a wiped workflow file.
	if strings.TrimSpace(secureWorkflowReponse.FinalOutput) == "" && strings.TrimSpace(inputYaml) != "" {
		log.Printf("SecureWorkflow produced empty output for non-empty input; restoring original input")
		secureWorkflowReponse.FinalOutput = inputYaml
		secureWorkflowReponse.HasErrors = true
	}

	// Setting appropriate flags
	secureWorkflowReponse.PinnedActions = pinnedActions
	secureWorkflowReponse.AddedHardenRunner = addedHardenRunner
	secureWorkflowReponse.AddedPermissions = addedPermissions
	secureWorkflowReponse.AddedMaintainedActions = replacedMaintainedActions
	secureWorkflowReponse.ReplacedRunnerLabels = replacedRunnerLabels
	secureWorkflowReponse.UsingSecureRepoPAT = pin.UsingSecureRepoPAT()

	if enableLogging {
		log.Printf("SecureWorkflow complete - PinnedActions: %v, AddedHardenRunner: %v, AddedPermissions: %v, AddedMaintainedActions: %v, ReplacedRunnerLabels: %v, HasErrors: %v, UsingSecureRepoPAT: %v",
			secureWorkflowReponse.PinnedActions,
			secureWorkflowReponse.AddedHardenRunner,
			secureWorkflowReponse.AddedPermissions,
			secureWorkflowReponse.AddedMaintainedActions,
			secureWorkflowReponse.ReplacedRunnerLabels,
			secureWorkflowReponse.HasErrors,
			secureWorkflowReponse.UsingSecureRepoPAT)
	}

	return secureWorkflowReponse, nil
}
