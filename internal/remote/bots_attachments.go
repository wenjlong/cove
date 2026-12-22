package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/core"

	"github.com/egoist/mygo/ui/markdown/parser"
)

const maxBotMarkdownAttachments = 16

// isBotDeliverableName filters markdown-linked deliverables so Bot transcript
// metadata does not expose every source/config file an assistant mentions.
func isBotDeliverableName(name string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(name))) {
	case ".pdf",
		".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx",
		".csv", ".tsv", ".rtf", ".epub", ".txt",
		".odt", ".ods", ".odp", ".pages", ".numbers", ".key",
		".zip", ".tar", ".gz", ".tgz", ".7z", ".rar",
		".mp3", ".wav", ".m4a", ".flac", ".ogg",
		".mp4", ".mov", ".webm", ".mkv",
		".html", ".htm",
		".apk", ".dmg", ".pkg", ".msi", ".exe",
		".ics", ".vcf",
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	default:
		return false
	}
}

func botChatAttachmentDir(store *bots.Store, botSlug, chatID string) string {
	return filepath.Join(store.BotDir(botSlug), "attachments", "chats", bots.SanitizeSlug(chatID))
}

func botWorkerAttachmentDir(store *bots.Store, botSlug, workerID string) string {
	return filepath.Join(store.BotDir(botSlug), "attachments", "workers", bots.SanitizeSlug(workerID))
}

func botGroupAttachmentDir(store *bots.Store, groupID string) string {
	return filepath.Join(store.Root(), "_groups", "attachments", bots.SanitizeSlug(groupID))
}

func botChatAttachmentURL(botID, chatID, msgID string, idx int) string {
	return fmt.Sprintf("/api/v1/bots/%s/chats/%s/messages/%s/attachments/%d",
		url.PathEscape(botID), url.PathEscape(chatID), url.PathEscape(msgID), idx)
}

func botWorkerAttachmentURL(botID, workerID, msgID string, idx int) string {
	return fmt.Sprintf("/api/v1/bots/%s/workers/%s/messages/%s/attachments/%d",
		url.PathEscape(botID), url.PathEscape(workerID), url.PathEscape(msgID), idx)
}

func botGroupAttachmentURL(groupID, msgID string, idx int) string {
	return fmt.Sprintf("/api/v1/bots/groups/%s/messages/%s/attachments/%d",
		url.PathEscape(groupID), url.PathEscape(msgID), idx)
}

func canonicalRoots(roots []string) []string {
	var out []string
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if !filepath.IsAbs(root) {
			continue
		}
		clean := filepath.Clean(root)
		if !slices.Contains(out, clean) {
			out = append(out, clean)
		}
		if resolved, err := filepath.EvalSymlinks(clean); err == nil && filepath.IsAbs(resolved) {
			resolved = filepath.Clean(resolved)
			if !slices.Contains(out, resolved) {
				out = append(out, resolved)
			}
		}
	}
	return out
}

func isRasterImageMIME(mt string) bool {
	base, _, err := mime.ParseMediaType(mt)
	if err != nil {
		base = mt
	}
	switch strings.ToLower(strings.TrimSpace(base)) {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
		return true
	default:
		return false
	}
}

// botAttachmentDisplayName restores the uploaded filename from StageAttachments'
// "N-<name>" disk layout while leaving ordinary agent deliverable names intact.
func botAttachmentDisplayName(absPath string) string {
	name := filepath.Base(absPath)
	parent := filepath.Base(filepath.Dir(absPath))
	if strings.HasPrefix(parent, "mobile-") {
		if i := strings.IndexByte(name, '-'); i > 0 && i+1 < len(name) {
			if _, err := strconv.Atoi(name[:i]); err == nil {
				return name[i+1:]
			}
		}
	}
	return name
}

// resolveBotAttachment confines rawPath strictly inside allowedRoots using
// parent-directory symlink resolution plus os.OpenRoot so leaf symlinks cannot escape.
func resolveBotAttachment(rawPath, baseDir string, allowedRoots []string, serveURL string, idx int) (messageFile, WireBotAttachment, bool) {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return messageFile{}, WireBotAttachment{}, false
	}
	var candidates []string
	addCandidate := func(candidate string) {
		if !filepath.IsAbs(candidate) {
			return
		}
		clean := filepath.Clean(candidate)
		if !slices.Contains(candidates, clean) {
			candidates = append(candidates, clean)
		}
	}
	if filepath.IsAbs(p) {
		addCandidate(p)
	} else {
		addCandidate(filepath.Join(baseDir, p))
		// Relative markdown links may be anchored at the bot workdir or worktree
		// rather than the attachment directory; try every allowed root.
		for _, root := range allowedRoots {
			root = strings.TrimSpace(root)
			if filepath.IsAbs(root) {
				addCandidate(filepath.Join(root, p))
			}
		}
	}

	canonRoots := canonicalRoots(allowedRoots)
	for _, absPath := range candidates {
		candidatePath := absPath
		if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(absPath)); err == nil && resolvedDir != "" {
			candidatePath = filepath.Join(filepath.Clean(resolvedDir), filepath.Base(absPath))
		}
		for _, root := range canonRoots {
			var rel string
			if r, err := filepath.Rel(root, absPath); err == nil && filepath.IsLocal(r) && r != "." {
				rel = r
			} else if candidatePath != absPath {
				if r, err := filepath.Rel(root, candidatePath); err == nil && filepath.IsLocal(r) && r != "." {
					rel = r
				}
			}
			if rel == "" {
				continue
			}
			diskName := filepath.Base(absPath)
			size, version, mimeType, ok := statMessageFile(root, rel, diskName)
			if !ok {
				continue
			}
			displayName := botAttachmentDisplayName(absPath)
			mf := messageFile{
				MessageFile: core.MessageFile{
					ID:       strconv.Itoa(idx),
					Name:     displayName,
					Path:     filepath.ToSlash(rel),
					Size:     size,
					Version:  version,
					MIMEType: mimeType,
				},
				root:    root,
				relPath: rel,
			}
			meta := WireBotAttachment{
				Index:    idx,
				Name:     displayName,
				Size:     size,
				MIMEType: mimeType,
				IsImage:  isRasterImageMIME(mimeType),
				URL:      serveURL,
			}
			return mf, meta, true
		}
	}
	return messageFile{}, WireBotAttachment{}, false
}

// botMarkdownDeliverables extracts local deliverable files linked from assistant
// Markdown (links, images, inline code, and file:// URLs) so mobile clients can
// preview/download agent outputs with the same safety boundary as uploads.
func botMarkdownDeliverables(text string) []string {
	if strings.TrimSpace(text) == "" || !strings.Contains(text, ".") {
		return nil
	}
	doc := parser.Parse(text)
	if doc == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	consider := func(raw string) {
		if len(out) >= maxBotMarkdownAttachments {
			return
		}
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		local := parseLocalFileDest(raw)
		if local == "" || !isBotDeliverableName(local) {
			return
		}
		key := filepath.Clean(local)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, local)
	}
	for i := 0; i < doc.Len(); i++ {
		for _, node := range doc.Inlines(i) {
			if node.Pending {
				continue
			}
			switch node.Kind {
			case parser.Link, parser.Image:
				consider(node.Dest)
			case parser.Code:
				candidate := strings.TrimSpace(node.Text)
				if looksLikeLocalFileSpan(candidate) {
					consider(candidate)
				}
			case parser.Text:
				if strings.Contains(node.Text, "file://") {
					for _, raw := range extractBareFileURLs(node.Text) {
						consider(raw)
					}
				}
			}
		}
	}
	return out
}

func botMessageAttachmentCandidates(msg bots.BotMessage) []string {
	if len(msg.Attachments) == 0 && strings.TrimSpace(msg.Text) == "" {
		return nil
	}
	candidates := append([]string(nil), msg.Attachments...)
	extras := botMarkdownDeliverables(msg.Text)
	if len(extras) > maxBotMarkdownAttachments {
		extras = extras[:maxBotMarkdownAttachments]
	}
	candidates = append(candidates, extras...)
	return candidates
}

type resolvedBotAttachment struct {
	Index int
	File  messageFile
	Meta  WireBotAttachment
}

func resolveBotAttachmentList(
	msg bots.BotMessage,
	baseDir string,
	allowedRoots []string,
	urlFor func(idx int) string,
) []resolvedBotAttachment {
	candidates := botMessageAttachmentCandidates(msg)
	if len(candidates) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []resolvedBotAttachment
	for i, raw := range candidates {
		mf, meta, ok := resolveBotAttachment(raw, baseDir, allowedRoots, urlFor(i), i)
		if !ok {
			continue
		}
		key := mf.root + "\x00" + mf.relPath
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, resolvedBotAttachment{Index: i, File: mf, Meta: meta})
	}
	return out
}

func buildBotAttachmentMeta(
	baseDir string,
	allowedRoots []string,
	urlFor func(idx int) string,
	msg bots.BotMessage,
) []WireBotAttachment {
	list := resolveBotAttachmentList(msg, baseDir, allowedRoots, urlFor)
	if len(list) == 0 {
		return nil
	}
	out := make([]WireBotAttachment, len(list))
	for i, att := range list {
		out[i] = att.Meta
	}
	return out
}

func botChatAllowedRoots(store *bots.Store, botSlug, chatID string) (baseDir string, roots []string) {
	botDir := store.BotDir(botSlug)
	return botDir, []string{botChatAttachmentDir(store, botSlug, chatID), botDir}
}

func botWorkerAllowedRoots(store *bots.Store, botSlug string, wk bots.BotWorker) (baseDir string, roots []string) {
	botDir := store.BotDir(botSlug)
	attachDir := botWorkerAttachmentDir(store, botSlug, wk.ID)
	roots = []string{attachDir}
	baseDir = botDir
	if wt := strings.TrimSpace(wk.WorktreePath); filepath.IsAbs(wt) {
		roots = append(roots, wt)
		baseDir = wt
	}
	roots = append(roots, botDir)
	return baseDir, roots
}

func botGroupAllowedRoots(mgr *bots.Manager, groupID, msgBotID string) (baseDir string, roots []string) {
	groupDir := botGroupAttachmentDir(mgr.Store(), groupID)
	roots = []string{groupDir}
	baseDir = groupDir
	if msgBotID != "" {
		if b := mgr.BotByID(msgBotID); b != nil {
			botDir := mgr.Store().BotDir(b.Slug)
			roots = append(roots, botDir)
			baseDir = botDir
		}
	}
	return baseDir, roots
}

func buildWireBotsSnapshot(mgr *bots.Manager, snap BotsSnapshot) wireBotsSnapshot {
	ws := wireBotsSnapshot{
		Modes:           snap.Modes,
		Goals:           snap.Goals,
		ConnectorStatus: snap.ConnectorStatus,
		DistillStatus:   snap.DistillStatus,
		ActiveRuns:      snap.ActiveRuns,
		HostName:        snap.HostName,
		Version:         snap.Version,
		EventSeq:        snap.EventSeq,
		Repos:           snap.Repos,
		Agents:          snap.Agents,
	}
	var store *bots.Store
	if mgr != nil {
		store = mgr.Store()
	}
	if len(snap.Bots) > 0 {
		ws.Bots = make([]*wireBot, len(snap.Bots))
		for i, b := range snap.Bots {
			wb := toWireBot(b)
			if store != nil && b != nil {
				for ci := range wb.Chats {
					baseDir, roots := botChatAllowedRoots(store, b.Slug, wb.Chats[ci].ID)
					for mi := range wb.Chats[ci].Messages {
						msg := &wb.Chats[ci].Messages[mi]
						msg.AttachmentMeta = buildBotAttachmentMeta(baseDir, roots, func(idx int) string {
							return botChatAttachmentURL(b.ID, wb.Chats[ci].ID, msg.ID, idx)
						}, msg.BotMessage)
					}
				}
				for wi := range wb.Workers {
					baseDir, roots := botWorkerAllowedRoots(store, b.Slug, wb.Workers[wi].BotWorker)
					for mi := range wb.Workers[wi].Messages {
						msg := &wb.Workers[wi].Messages[mi]
						msg.AttachmentMeta = buildBotAttachmentMeta(baseDir, roots, func(idx int) string {
							return botWorkerAttachmentURL(b.ID, wb.Workers[wi].ID, msg.ID, idx)
						}, msg.BotMessage)
					}
				}
			}
			ws.Bots[i] = wb
		}
	}
	if len(snap.Groups) > 0 {
		ws.Groups = make([]wireBotGroup, len(snap.Groups))
		for i, g := range snap.Groups {
			wg := wireBotGroup{BotGroup: g, Messages: toWireMessages(g.Messages)}
			if mgr != nil {
				for mi := range wg.Messages {
					msg := &wg.Messages[mi]
					baseDir, roots := botGroupAllowedRoots(mgr, g.ID, msg.BotID)
					msg.AttachmentMeta = buildBotAttachmentMeta(baseDir, roots, func(idx int) string {
						return botGroupAttachmentURL(g.ID, msg.ID, idx)
					}, msg.BotMessage)
				}
			}
			ws.Groups[i] = wg
		}
	}
	return ws
}

func wireBotChatMessage(store *bots.Store, b *bots.Bot, chatID string, msg bots.BotMessage) wireBotMessage {
	baseDir, roots := botChatAllowedRoots(store, b.Slug, chatID)
	meta := buildBotAttachmentMeta(baseDir, roots, func(idx int) string {
		return botChatAttachmentURL(b.ID, chatID, msg.ID, idx)
	}, msg)
	return wireBotMessage{BotMessage: msg, Streaming: msg.Streaming, AttachmentMeta: meta}
}

func wireBotWorkerMessage(store *bots.Store, b *bots.Bot, wk bots.BotWorker, msg bots.BotMessage) wireBotMessage {
	baseDir, roots := botWorkerAllowedRoots(store, b.Slug, wk)
	meta := buildBotAttachmentMeta(baseDir, roots, func(idx int) string {
		return botWorkerAttachmentURL(b.ID, wk.ID, msg.ID, idx)
	}, msg)
	return wireBotMessage{BotMessage: msg, Streaming: msg.Streaming, AttachmentMeta: meta}
}

func wireBotGroupMessage(mgr *bots.Manager, groupID string, msg bots.BotMessage) wireBotMessage {
	baseDir, roots := botGroupAllowedRoots(mgr, groupID, msg.BotID)
	meta := buildBotAttachmentMeta(baseDir, roots, func(idx int) string {
		return botGroupAttachmentURL(groupID, msg.ID, idx)
	}, msg)
	return wireBotMessage{BotMessage: msg, Streaming: msg.Streaming, AttachmentMeta: meta}
}

func decodeMultipartBotAttachmentMessage(w http.ResponseWriter, r *http.Request) (BotMessageInput, []core.AttachmentUpload, int, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !strings.EqualFold(mediaType, "multipart/form-data") {
		return BotMessageInput{}, nil, http.StatusBadRequest, errors.New("multipart/form-data required")
	}
	raw, uploads, err := readMultipartAttachments(w, r)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || errors.Is(err, errAttachmentTooLarge) {
			return BotMessageInput{}, nil, http.StatusRequestEntityTooLarge, err
		}
		return BotMessageInput{}, nil, http.StatusBadRequest, err
	}
	if len(uploads) == 0 {
		return BotMessageInput{}, nil, http.StatusBadRequest, errors.New("at least one file attachment is required")
	}
	var in BotMessageInput
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return BotMessageInput{}, nil, http.StatusBadRequest, errors.New("invalid metadata json")
		}
	}
	return in, uploads, http.StatusOK, nil
}

func parseAttachmentIndex(raw string, count int) (int, bool) {
	if raw == "" || count <= 0 {
		return 0, false
	}
	idx, err := strconv.Atoi(raw)
	if err != nil || idx < 0 || idx >= count || strconv.Itoa(idx) != raw {
		return 0, false
	}
	return idx, true
}

func (s *Server) serveBotAttachment(w http.ResponseWriter, r *http.Request, mf messageFile, meta WireBotAttachment) {
	if meta.IsImage && r.URL.Query().Get("download") != "1" && meta.Size <= maxMessageImageBytes {
		img := messageImage{
			MessageImage: core.MessageImage{ID: mf.ID, Alt: mf.Name},
			root:         mf.root,
			path:         mf.relPath,
		}
		if serveMessageImageWithOptions(w, r, img, parseImageServeOptions(r), s.thumbs) {
			return
		}
	}
	if serveMessageFile(w, r, mf) {
		return
	}
	writeJSONError(w, http.StatusNotFound, "attachment not found")
}

func stagedPaths(staged []core.StagedAttachment) []string {
	if len(staged) == 0 {
		return nil
	}
	out := make([]string, len(staged))
	for i, st := range staged {
		out[i] = st.Path
	}
	return out
}

func (s *Server) handleSendBotChatAttachments(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	defer r.Body.Close()
	bh := s.requireBots(w)
	if bh == nil {
		return
	}
	botID := r.PathValue("id")
	chatID := r.PathValue("chatID")
	b := bh.mgr.BotByID(botID)
	if b == nil {
		writeJSONError(w, http.StatusNotFound, "bot not found")
		return
	}
	if chatID == "" && len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
	}
	foundChat := false
	for _, ch := range b.Chats {
		if ch.ID == chatID {
			foundChat = true
			break
		}
	}
	if !foundChat {
		writeJSONError(w, http.StatusNotFound, "chat not found")
		return
	}
	in, uploads, status, err := decodeMultipartBotAttachmentMessage(w, r)
	if err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	staged, cleanup, err := core.StageAttachments(botChatAttachmentDir(bh.mgr.Store(), b.Slug, chatID), uploads)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.dispatchBotChatMessage(w, r, dev, bh, b, chatID, in, staged, cleanup)
}

func (s *Server) handleSendBotWorkerAttachments(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	defer r.Body.Close()
	bh := s.requireBots(w)
	if bh == nil {
		return
	}
	botID := r.PathValue("id")
	workerID := r.PathValue("workerID")
	b := bh.mgr.BotByID(botID)
	if b == nil {
		writeJSONError(w, http.StatusNotFound, "bot not found")
		return
	}
	var wk *bots.BotWorker
	for i := range b.Workers {
		if b.Workers[i].ID == workerID {
			cp := b.Workers[i]
			wk = &cp
			break
		}
	}
	if wk == nil {
		writeJSONError(w, http.StatusNotFound, "worker not found")
		return
	}
	in, uploads, status, err := decodeMultipartBotAttachmentMessage(w, r)
	if err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	staged, cleanup, err := core.StageAttachments(botWorkerAttachmentDir(bh.mgr.Store(), b.Slug, workerID), uploads)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.dispatchBotWorkerMessage(w, r, dev, bh, b, *wk, workerID, in, staged, cleanup)
}

func (s *Server) handleSendBotGroupAttachments(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	defer r.Body.Close()
	bh := s.requireBots(w)
	if bh == nil {
		return
	}
	groupID := r.PathValue("id")
	if bh.mgr.GroupByID(groupID) == nil {
		writeJSONError(w, http.StatusNotFound, "group not found")
		return
	}
	in, uploads, status, err := decodeMultipartBotAttachmentMessage(w, r)
	if err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	staged, cleanup, err := core.StageAttachments(botGroupAttachmentDir(bh.mgr.Store(), groupID), uploads)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.dispatchBotGroupMessage(w, r, dev, bh, groupID, in, staged, cleanup)
}

func findBotMessage(messages []bots.BotMessage, msgID string) (bots.BotMessage, bool) {
	for _, m := range messages {
		if m.ID == msgID {
			return m, true
		}
	}
	return bots.BotMessage{}, false
}

// serveBotAttachmentFromMessage validates the requested attachment index and
// resolves/serves it from one Bot message. Returns false when the index is
// invalid or no safe file was resolved; callers emit the 404 response.
func (s *Server) serveBotAttachmentFromMessage(
	w http.ResponseWriter,
	r *http.Request,
	m bots.BotMessage,
	baseDir string,
	allowedRoots []string,
	urlFor func(idx int) string,
) bool {
	idx, ok := parseAttachmentIndex(r.PathValue("idx"), len(botMessageAttachmentCandidates(m)))
	if !ok {
		return false
	}
	for _, att := range resolveBotAttachmentList(m, baseDir, allowedRoots, urlFor) {
		if att.Index == idx {
			s.serveBotAttachment(w, r, att.File, att.Meta)
			return true
		}
	}
	return false
}

func (s *Server) handleGetBotChatAttachment(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	bh := s.requireBots(w)
	if bh == nil {
		return
	}
	b := bh.mgr.BotByID(r.PathValue("id"))
	if b == nil {
		writeJSONError(w, http.StatusNotFound, "bot not found")
		return
	}
	chatID := r.PathValue("chatID")
	msgID := r.PathValue("msgID")
	for _, ch := range b.Chats {
		if ch.ID != chatID {
			continue
		}
		if m, ok := findBotMessage(ch.Messages, msgID); ok {
			baseDir, roots := botChatAllowedRoots(bh.mgr.Store(), b.Slug, ch.ID)
			if s.serveBotAttachmentFromMessage(w, r, m, baseDir, roots, func(i int) string {
				return botChatAttachmentURL(b.ID, ch.ID, m.ID, i)
			}) {
				return
			}
		}
		break
	}
	writeJSONError(w, http.StatusNotFound, "attachment not found")
}

func (s *Server) handleGetBotWorkerAttachment(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	bh := s.requireBots(w)
	if bh == nil {
		return
	}
	b := bh.mgr.BotByID(r.PathValue("id"))
	if b == nil {
		writeJSONError(w, http.StatusNotFound, "bot not found")
		return
	}
	workerID := r.PathValue("workerID")
	msgID := r.PathValue("msgID")
	for _, wk := range b.Workers {
		if wk.ID != workerID {
			continue
		}
		if m, ok := findBotMessage(wk.Messages, msgID); ok {
			baseDir, roots := botWorkerAllowedRoots(bh.mgr.Store(), b.Slug, wk)
			if s.serveBotAttachmentFromMessage(w, r, m, baseDir, roots, func(i int) string {
				return botWorkerAttachmentURL(b.ID, wk.ID, m.ID, i)
			}) {
				return
			}
		}
		break
	}
	writeJSONError(w, http.StatusNotFound, "attachment not found")
}

func (s *Server) handleGetBotGroupAttachment(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	bh := s.requireBots(w)
	if bh == nil {
		return
	}
	g := bh.mgr.GroupByID(r.PathValue("id"))
	if g == nil {
		writeJSONError(w, http.StatusNotFound, "group not found")
		return
	}
	if m, ok := findBotMessage(g.Messages, r.PathValue("msgID")); ok {
		baseDir, roots := botGroupAllowedRoots(bh.mgr, g.ID, m.BotID)
		if s.serveBotAttachmentFromMessage(w, r, m, baseDir, roots, func(i int) string {
			return botGroupAttachmentURL(g.ID, m.ID, i)
		}) {
			return
		}
	}
	writeJSONError(w, http.StatusNotFound, "attachment not found")
}

type stagedAttachmentGuard struct {
	accepted bool
	cleanup  func()
}

func newStagedAttachmentGuard(cleanup func()) *stagedAttachmentGuard {
	return &stagedAttachmentGuard{cleanup: cleanup}
}

func (g *stagedAttachmentGuard) accept() { g.accepted = true }

func (g *stagedAttachmentGuard) close() {
	if !g.accepted && g.cleanup != nil {
		g.cleanup()
	}
}

// botRemoteOwnerLabel resolves the remote sender label, falling back when the
// paired device has no display name.
func botRemoteOwnerLabel(dev PairedDevice, fallback string) string {
	if name := strings.TrimSpace(dev.Name); name != "" {
		return "Owner · " + name
	}
	return fallback
}

// botRemoteUserMessage validates common remote Bot message input and builds
// the persisted user message payload.
func botRemoteUserMessage(w http.ResponseWriter, text string, staged []core.StagedAttachment, sender string) (bots.BotMessage, bool) {
	if text == "" && len(staged) == 0 {
		writeJSONError(w, http.StatusBadRequest, "text is required")
		return bots.BotMessage{}, false
	}
	return bots.BotMessage{
		Kind:        "user",
		Sender:      sender,
		Text:        text,
		Attachments: stagedPaths(staged),
	}, true
}

// writeAcceptedBotResponse assembles optional attachment metadata onto an
// accepted remote Bot message response.
func writeAcceptedBotResponse(w http.ResponseWriter, resp map[string]any, attachments []WireBotAttachment) {
	if len(attachments) > 0 {
		resp["attachments"] = attachments
	}
	writeJSON(w, http.StatusAccepted, resp)
}

func (s *Server) dispatchBotChatMessage(
	w http.ResponseWriter,
	r *http.Request,
	dev PairedDevice,
	bh *botsHub,
	b *bots.Bot,
	chatID string,
	in BotMessageInput,
	staged []core.StagedAttachment,
	cleanup func(),
) {
	guard := newStagedAttachmentGuard(cleanup)
	defer guard.close()
	if chatID == "" && len(b.Chats) > 0 {
		chatID = b.Chats[0].ID
	}
	foundChat := false
	for _, ch := range b.Chats {
		if ch.ID == chatID {
			foundChat = true
			break
		}
	}
	if !foundChat {
		writeJSONError(w, http.StatusNotFound, "chat not found")
		return
	}
	text := strings.TrimSpace(in.Text)
	sender := strings.TrimSpace(in.Sender)
	if sender == "" {
		sender = botRemoteOwnerLabel(dev, "Owner · Remote")
	}
	userInput, ok := botRemoteUserMessage(w, text, staged, sender)
	if !ok {
		return
	}
	userMsg, err := bh.mgr.AppendChatMessage(b.ID, chatID, userInput)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	guard.accept()
	store := bh.mgr.Store()
	wireUser := wireBotChatMessage(store, b, chatID, userMsg)
	attachments := wireUser.AttachmentMeta

	// Support `/worker <prompt>` shorthand remotely as well.
	if strings.HasPrefix(strings.ToLower(text), "/worker ") {
		task := strings.TrimSpace(text[len("/worker "):])
		if task != "" {
			wk, wErr := s.launchRemoteBotWorker(r.Context(), bh, b, chatID, "", task)
			if wErr != nil {
				writeJSONError(w, http.StatusInternalServerError, wErr.Error())
				return
			}
			writeAcceptedBotResponse(w, map[string]any{"worker": wk, "user_message": wireUser}, attachments)
			return
		}
	}

	if bh.runner == nil {
		// Deterministic offline/test reply when no CLI runner is configured.
		rep, _ := bh.mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
			Kind:  "assistant",
			BotID: b.ID,
			Text:  fmt.Sprintf("%s received your message on remote host.", b.Name),
		})
		writeAcceptedBotResponse(w, map[string]any{
			"message":      wireBotChatMessage(store, b, chatID, rep),
			"user_message": wireUser,
		}, attachments)
		return
	}

	sessionID := ""
	for _, ch := range b.Chats {
		if ch.ID == chatID {
			sessionID = ch.SessionID
			break
		}
	}
	assistantMsg, err := bh.mgr.AppendChatMessage(b.ID, chatID, bots.BotMessage{
		Kind:      "assistant",
		BotID:     b.ID,
		Streaming: true,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	workDir := store.BotDir(b.Slug)
	_ = os.MkdirAll(workDir, 0o700)
	prov := agent.ParseProvider(b.Provider)
	prompt, images, files := core.AttachmentPrompt(text, staged)
	if sessionID == "" {
		prompt = bots.BuildTurnPrompt(b, prompt, bots.TurnPromptOptions{
			IsFirstTurn: true,
			InputLabel:  "User message:",
		})
	}
	req := agent.RunRequest{
		Provider:     prov,
		WorktreePath: workDir,
		Prompt:       prompt,
		Images:       images,
		Files:        files,
		SessionID:    sessionID,
		Model:        strings.TrimSpace(b.Model),
		Effort:       strings.TrimSpace(b.Effort),
		ServiceTier:  strings.TrimSpace(b.ServiceTier),
		Mode:         bots.ParsePermissionMode(prov, b.PermissionMode),
		ThreadID:     "bot::" + b.ID + "::" + chatID,
		Environment:  bh.mgr.ControlEnv(b.ID, chatID, nil),
	}
	runKey := "chat:" + b.ID + ":" + chatID
	bh.streamRemoteBotTurn(
		runKey,
		req,
		b.ID,
		chatID,
		"",
		func(sid string) { _ = bh.mgr.SetChatSessionID(b.ID, chatID, sid) },
		func(mutate func(*bots.BotMessage), persist bool) {
			_ = bh.mgr.UpdateChatMessage(b.ID, chatID, assistantMsg.ID, mutate, persist)
		},
		nil,
	)
	writeAcceptedBotResponse(w, map[string]any{
		"message":      wireBotChatMessage(store, b, chatID, assistantMsg),
		"user_message": wireUser,
	}, attachments)
}

func (s *Server) dispatchBotWorkerMessage(
	w http.ResponseWriter,
	r *http.Request,
	dev PairedDevice,
	bh *botsHub,
	b *bots.Bot,
	wk bots.BotWorker,
	workerID string,
	in BotMessageInput,
	staged []core.StagedAttachment,
	cleanup func(),
) {
	guard := newStagedAttachmentGuard(cleanup)
	defer guard.close()
	text := strings.TrimSpace(in.Text)
	userInput, ok := botRemoteUserMessage(w, text, staged, "Owner · Step in")
	if !ok {
		return
	}
	userMsg, err := bh.mgr.AppendWorkerMessage(b.ID, workerID, userInput)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	guard.accept()
	store := bh.mgr.Store()
	wireUser := wireBotWorkerMessage(store, b, wk, userMsg)
	attachments := wireUser.AttachmentMeta
	if bh.runner == nil {
		writeAcceptedBotResponse(w, map[string]any{"ok": true, "user_message": wireUser}, attachments)
		return
	}
	assistantMsg, err := bh.mgr.AppendWorkerMessage(b.ID, workerID, bots.BotMessage{
		Kind:      "assistant",
		BotID:     b.ID,
		Streaming: true,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	workDir := wk.WorktreePath
	if workDir == "" {
		workDir = store.BotDir(b.Slug)
	}
	_ = os.MkdirAll(workDir, 0o700)
	prov := agent.ParseProvider(b.Provider)
	prompt, images, files := core.AttachmentPrompt(text, staged)
	req := agent.RunRequest{
		Provider:     prov,
		WorktreePath: workDir,
		Prompt:       prompt,
		Images:       images,
		Files:        files,
		SessionID:    wk.SessionID,
		Model:        strings.TrimSpace(b.Model),
		Effort:       strings.TrimSpace(b.Effort),
		ServiceTier:  strings.TrimSpace(b.ServiceTier),
		Mode:         bots.ParsePermissionMode(prov, b.PermissionMode),
		ThreadID:     "bot-wk::" + b.ID + "::" + workerID,
		Environment:  bh.mgr.ControlEnv(b.ID, wk.ChatID, nil),
	}
	bh.streamRemoteBotTurn(
		"wk:"+workerID,
		req,
		b.ID,
		"",
		workerID,
		func(sid string) { _ = bh.mgr.SetWorkerSessionID(b.ID, workerID, sid) },
		func(mutate func(*bots.BotMessage), persist bool) {
			_ = bh.mgr.UpdateWorkerMessage(b.ID, workerID, assistantMsg.ID, mutate, persist)
		},
		func(failed bool) {
			bh.finalizeWorkerStatus(b.ID, workerID, wk.WorktreePath, failed)
		},
	)
	writeAcceptedBotResponse(w, map[string]any{
		"message":      wireBotWorkerMessage(store, b, wk, assistantMsg),
		"user_message": wireUser,
	}, attachments)
}

func (s *Server) dispatchBotGroupMessage(
	w http.ResponseWriter,
	r *http.Request,
	dev PairedDevice,
	bh *botsHub,
	groupID string,
	in BotMessageInput,
	staged []core.StagedAttachment,
	cleanup func(),
) {
	guard := newStagedAttachmentGuard(cleanup)
	defer guard.close()
	if bh.mgr.GroupByID(groupID) == nil {
		writeJSONError(w, http.StatusNotFound, "group not found")
		return
	}
	text := strings.TrimSpace(in.Text)
	sender := strings.TrimSpace(in.Sender)
	if sender == "" {
		sender = botRemoteOwnerLabel(dev, "Owner")
	}
	userInput, ok := botRemoteUserMessage(w, text, staged, sender)
	if !ok {
		return
	}
	if bh.runner == nil {
		userMsg, _, err := bh.mgr.RouteGroupMessageWithAttachments(groupID, userInput.Sender, userInput.Text, userInput.Attachments)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		guard.accept()
		wireUser := wireBotGroupMessage(bh.mgr, groupID, userMsg)
		writeAcceptedBotResponse(w, map[string]any{"ok": true, "user_message": wireUser}, wireUser.AttachmentMeta)
		return
	}
	userMsg, err := bh.mgr.AppendGroupMessage(groupID, userInput)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	guard.accept()
	wireUser := wireBotGroupMessage(bh.mgr, groupID, userMsg)
	responders := bh.mgr.ResolveGroupResponders(groupID, text)
	prompt, images, files := core.AttachmentPrompt(text, staged)
	for _, responder := range responders {
		b := responder
		msg, err := bh.mgr.AppendGroupMessage(groupID, bots.BotMessage{
			Kind:      "assistant",
			BotID:     b.ID,
			Streaming: true,
		})
		if err != nil {
			continue
		}
		workDir := bh.mgr.Store().BotDir(b.Slug)
		_ = os.MkdirAll(workDir, 0o700)
		prov := agent.ParseProvider(b.Provider)
		req := agent.RunRequest{
			Provider:     prov,
			WorktreePath: workDir,
			Prompt: bots.BuildTurnPrompt(b, prompt, bots.TurnPromptOptions{
				IsFirstTurn: true,
				InputLabel:  "User message:",
			}),
			Images:      images,
			Files:       files,
			Model:       strings.TrimSpace(b.Model),
			Effort:      strings.TrimSpace(b.Effort),
			ServiceTier: strings.TrimSpace(b.ServiceTier),
			Mode:        bots.ParsePermissionMode(prov, b.PermissionMode),
			ThreadID:    "bot-grp::" + groupID + "::" + b.ID,
			Environment: bh.mgr.ControlEnv(b.ID, "", nil),
		}
		bh.streamRemoteBotTurn(
			"grp:"+groupID+":"+b.ID,
			req,
			b.ID,
			"",
			"",
			nil,
			func(mutate func(*bots.BotMessage), persist bool) {
				_ = bh.mgr.UpdateGroupMessage(groupID, msg.ID, mutate, persist)
			},
			nil,
		)
	}
	writeAcceptedBotResponse(w, map[string]any{
		"responders":   len(responders),
		"user_message": wireUser,
	}, wireUser.AttachmentMeta)
}
