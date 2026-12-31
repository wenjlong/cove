package core

import (
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"cove/internal/harness"
)

func resolveTurnWorkDir(th *Thread) string {
	if th == nil {
		return ""
	}
	if th.ImportedDir != nil {
		return *th.ImportedDir
	}
	if p := strings.TrimSpace(th.WorktreePath); p != "" {
		return expandHomeDir(p)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func turnAttachments(attachments []StagedAttachment) []harness.Attachment {
	if len(attachments) == 0 {
		return nil
	}
	out := make([]harness.Attachment, 0, len(attachments))
	for _, attachment := range attachments {
		kind := harness.AttachmentFile
		if attachment.IsImage {
			kind = harness.AttachmentImage
		}
		name := strings.TrimSpace(attachment.Name)
		if name == "" && attachment.Path != "" {
			name = filepath.Base(attachment.Path)
		}
		mimeType := mime.TypeByExtension(filepath.Ext(attachment.Path))
		if attachment.IsDir {
			mimeType = "inode/directory"
		} else if mimeType == "" && attachment.IsImage {
			mimeType = "image/*"
		}
		out = append(out, harness.Attachment{
			Kind:     kind,
			Path:     attachment.Path,
			Name:     name,
			MIMEType: mimeType,
		})
	}
	return out
}

// buildHandoffContext converts host handoff metadata and canonical prior
// conversation data into the neutral contract shape. Adapters own formatting
// and materialization.
func (e *Engine) buildHandoffContext(th *Thread, userMsg Message, in SendMessageInput) *harness.HandoffContext {
	if in.Handoff == nil {
		return nil
	}
	var source *Thread
	if e != nil && th != nil {
		if th.HandoffSource != "" && th.HandoffSource != th.ID {
			source = e.findThreadLocked(th.HandoffSource)
		}
		if source == nil {
			source = th
		}
		// Caller holds Engine.mu (read or write).
		var messages []Message
		if source != nil {
			messages = slices.Clone(source.Messages)
		}
		turns := make([]harness.SessionTurn, 0, len(messages))
		for _, m := range messages {
			if m.ID == userMsg.ID || m.IsStreaming || m.Role == "" || m.AutoHandoff {
				continue
			}
			turn := harness.SessionTurn{IsUser: m.Role == "user", Text: m.Text}
			if len(m.ReasoningSteps) > 0 {
				turn.Reasoning = slices.Clone(m.ReasoningSteps)
			}
			if len(m.Tools) > 0 {
				for _, tool := range m.Tools {
					turn.Tools = append(turn.Tools, harness.SessionToolCall{
						ID:      tool.ID,
						Kind:    tool.Kind,
						Action:  harness.ToolAction(tool.Action),
						Target:  tool.Target,
						Summary: tool.Summary,
						Label:   tool.Label,
						Detail:  tool.Output,
						Failed:  tool.Failed,
					})
				}
			}
			if m.Usage != nil {
				turn.Usage = &harness.Usage{
					InputTokens:    m.Usage.InputTokens,
					OutputTokens:   m.Usage.OutputTokens,
					CachedTokens:   m.Usage.CachedTokens,
					ThinkingTokens: m.Usage.ThinkingTokens,
					TotalTokens:    m.Usage.TotalTokens,
					ContextUsed:    m.Usage.ContextUsed,
					ContextWindow:  m.Usage.ContextWindow,
					CostUSD:        m.Usage.CostUSD,
				}
			}
			turns = append(turns, turn)
		}
		ctx := &harness.HandoffContext{Turns: turns}
		if note := in.Handoff.Context; note != "" {
			ctx.Note = note
		}
		return ctx
	}
	return &harness.HandoffContext{Note: in.Handoff.Context}
}

// buildTurnRequest is the single owner of neutral TurnRequest construction for
// every non-demo thread turn, on desktop and headless hosts alike.
func (e *Engine) buildTurnRequest(adapter harness.Adapter, th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment, forkSession bool) harness.TurnRequest {
	prompt := userMsg.Text
	if len(in.QuotedFiles) > 0 {
		prompt = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(in.QuotedFiles, ", "), prompt)
	}
	harnessID := harness.ID(th.Provider)
	if adapter != nil {
		harnessID = adapter.ID()
	}
	sessionID := strings.TrimSpace(th.SessionID)
	requireExisting := th.ImportedDir != nil && sessionID != ""
	session := harness.SessionIntent{Mode: harness.SessionNew, Ref: harness.SessionRef{Harness: harnessID}}
	switch {
	case sessionID != "" && forkSession:
		session = harness.SessionIntent{
			Mode:            harness.SessionFork,
			Ref:             harness.SessionRef{Harness: harnessID, ID: sessionID},
			RequireExisting: requireExisting,
		}
	case sessionID != "":
		session = harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: harnessID, ID: sessionID},
			RequireExisting: requireExisting,
		}
	}
	return harness.TurnRequest{
		ThreadID:       th.ID,
		WorkspaceDir:   resolveTurnWorkDir(th),
		Prompt:         prompt,
		Attachments:    turnAttachments(attachments),
		Session:        session,
		Model:          harness.ModelID(th.ModelID),
		Effort:         harness.EffortID(th.Effort),
		PermissionMode: harness.PermissionModeID(th.PermissionMode),
		ServiceTier:    harness.ServiceTierID(firstNonEmptyStr(th.serviceTier, th.ServiceTier)),
		ContextWindow:  harness.ContextWindowID(th.ContextWindowID),
		Handoff:        e.buildHandoffContext(th, userMsg, in),
	}
}

// cloneTurnRequest isolates host-side-effect hooks from the outgoing request.
func cloneTurnRequest(req harness.TurnRequest) harness.TurnRequest {
	cp := req
	cp.Attachments = slices.Clone(req.Attachments)
	cp.AddDirs = slices.Clone(req.AddDirs)
	if req.MCPServers != nil {
		cp.MCPServers = make([]harness.MCPServer, len(req.MCPServers))
		for i, server := range req.MCPServers {
			cloned := make(harness.MCPServer, len(server))
			for k, v := range server {
				cloned[k] = v
			}
			cp.MCPServers[i] = cloned
		}
	}
	if req.Handoff != nil {
		handoff := *req.Handoff
		handoff.Turns = slices.Clone(req.Handoff.Turns)
		for i := range handoff.Turns {
			handoff.Turns[i].Reasoning = slices.Clone(handoff.Turns[i].Reasoning)
			handoff.Turns[i].Tools = slices.Clone(handoff.Turns[i].Tools)
			if handoff.Turns[i].Usage != nil {
				usage := *handoff.Turns[i].Usage
				handoff.Turns[i].Usage = &usage
			}
		}
		cp.Handoff = &handoff
	}
	return cp
}
