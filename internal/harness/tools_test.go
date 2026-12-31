package harness

import "testing"

func TestKindForAction(t *testing.T) {
	cases := []struct {
		action   ToolAction
		fallback string
		want     string
	}{
		{ToolActionRead, "other", "file"},
		{ToolActionEdit, "other", "edit"},
		{ToolActionWrite, "other", "edit"},
		{ToolActionDelete, "other", "delete"},
		{ToolActionSearch, "other", "search"},
		{ToolActionFind, "other", "find"},
		{ToolActionCommand, "other", "command"},
		{ToolActionWebSearch, "other", "web"},
		{ToolActionWebFetch, "other", "web"},
		{ToolActionSubagent, "other", "subagent"},
		{ToolActionPlan, "other", "plan"},
		{ToolActionMCP, "other", "mcp"},
		{ToolActionAsk, "other", "status"},
		{ToolActionTool, "custom", "custom"},
		{ToolAction(""), "", "file"},
	}
	for _, tc := range cases {
		if got := KindForAction(tc.action, tc.fallback); got != tc.want {
			t.Errorf("KindForAction(%q, %q) = %q, want %q", tc.action, tc.fallback, got, tc.want)
		}
	}
}
