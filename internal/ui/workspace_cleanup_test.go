package coveui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestLegacyProductionOwnershipPathsRemoved pins the final ownership cleanup:
// production UI code must not regrow legacy event projection helpers, test-only
// setters, Demo identity branches, echo suppression, or repair paths.
func TestLegacyProductionOwnershipPathsRemoved(t *testing.T) {
	forbidden := []*regexp.Regexp{
		regexp.MustCompile(`\bapplyAgentEventView\b`),
		regexp.MustCompile(`\bapplyGoalReport\b`),
		regexp.MustCompile(`\bapplySessionConfig\b`),
		regexp.MustCompile(`\bapplyThinking\b`),
		regexp.MustCompile(`\bapplyText\b`),
		regexp.MustCompile(`\bupdateStatus\b`),
		regexp.MustCompile(`\bsettleRetry\b`),
		regexp.MustCompile(`\bsyncAgentEvent\b`),
		regexp.MustCompile(`\bupdateTasks\b`),
		regexp.MustCompile(`\benqueueMessage\b`),
		regexp.MustCompile(`\bpromoteQueuedMessage\b`),
		regexp.MustCompile(`\bengineSteerQueuedMessage\b`),
		regexp.MustCompile(`\bsteerQueuedMessageForEngine\b`),
		regexp.MustCompile(`\bthreadHasLiveMessage\b`),
		regexp.MustCompile(`\bfilepathBaseAny\b`),
		regexp.MustCompile(`\bthreadDisplayTitle\b`),
		regexp.MustCompile(`\bthreadCanonicalTitle\b`),
		regexp.MustCompile(`\bcanonicalThreadIDs\b`),
		regexp.MustCompile(`\bmdPreviewKey\b`),
		regexp.MustCompile(`\bsetModelID\b`),
		regexp.MustCompile(`\blatestAssistantMessage\b`),
		regexp.MustCompile(`\beditHistory\b`),
		regexp.MustCompile(`\brenderMessageImageGallery\b`),
		regexp.MustCompile(`\bdeleteRepo\b`),
		regexp.MustCompile(`\bbumpThreadMessagesLocked\b`),
		regexp.MustCompile(`\bsaveQueue\b`),
		regexp.MustCompile(`\brestoreQueue\b`),
		regexp.MustCompile(`\b(?:IsDemo|isDemo|demoBranch|demoSeed)\b`),
		regexp.MustCompile(`\b(?:echoSuppress\w*|mutedMutation\w*|repairQuestion\w*|legacyQuestionRepair|staleProjection\w*)\b`),
		regexp.MustCompile(`\b\w+ForTest\b`),
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatal(err)
		}
		source := string(data)
		for _, pattern := range forbidden {
			if loc := pattern.FindStringIndex(source); loc != nil {
				t.Fatalf("legacy production ownership helper %q remains in %s", pattern.String(), name)
			}
		}
	}
}
