package harness

// KindForAction returns the canonical UI icon kind for a ToolAction.
func KindForAction(action ToolAction, fallback string) string {
	switch action {
	case ToolActionRead:
		return "file"
	case ToolActionEdit, ToolActionWrite:
		return "edit"
	case ToolActionDelete:
		return "delete"
	case ToolActionSearch:
		return "search"
	case ToolActionFind:
		return "find"
	case ToolActionCommand:
		return "command"
	case ToolActionWebSearch, ToolActionWebFetch:
		return "web"
	case ToolActionSubagent:
		return "subagent"
	case ToolActionPlan:
		return "plan"
	case ToolActionMCP:
		return "mcp"
	case ToolActionAsk:
		return "status"
	default:
		if fallback != "" {
			return fallback
		}
		return "file"
	}
}
