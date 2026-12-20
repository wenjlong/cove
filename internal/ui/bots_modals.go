package coveui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/bots"
	"cove/internal/components"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/remote"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) botSelectableAgents() []modelOption {
	if list := a.selectableAgents(); len(list) > 0 {
		return list
	}
	var enabled []modelOption
	for _, opt := range availableModels {
		if a.EnabledAgents[opt.Provider] {
			enabled = append(enabled, opt)
		}
	}
	if len(enabled) > 0 {
		return enabled
	}
	return availableModels
}

// remoteBotAgentsFromCatalog filters a remote host's agent catalog down to
// agents that are both enabled and installed on that host, preserving known
// Cove display metadata while keeping any newer remote-only provider IDs.
func remoteBotAgentsFromCatalog(catalog []core.AgentInfo) []modelOption {
	if len(catalog) == 0 {
		return nil
	}
	byID := make(map[Provider]modelOption, len(availableModels))
	for _, opt := range availableModels {
		byID[opt.Provider] = opt
	}
	seen := make(map[Provider]bool, len(catalog))
	out := make([]modelOption, 0, len(catalog))
	for _, ag := range catalog {
		if !ag.Enabled || !ag.Installed {
			continue
		}
		rawID := strings.TrimSpace(ag.ID)
		if rawID == "" {
			continue
		}
		prov := Provider(agent.ParseProvider(rawID))
		if seen[prov] {
			continue
		}
		if opt, ok := byID[prov]; ok {
			out = append(out, opt)
		} else {
			name := strings.TrimSpace(ag.Name)
			if name == "" {
				name = rawID
			}
			label := strings.TrimSpace(ag.Label)
			if label == "" {
				label = name
			}
			out = append(out, modelOption{
				Provider: prov,
				Name:     name,
				Label:    label,
			})
		}
		seen[prov] = true
	}
	return out
}

func modelChoicesFromRemote(prov Provider, opts []core.ModelOption) []agent.ModelChoice {
	if len(opts) == 0 {
		return nil
	}
	defaults := agent.DefaultModels(agent.Provider(prov))
	byID := make(map[string]agent.ModelChoice, len(defaults))
	for _, d := range defaults {
		byID[d.ID] = d
	}
	out := make([]agent.ModelChoice, 0, len(opts))
	for _, m := range opts {
		ch := agent.ModelChoice{
			ID:            m.ID,
			Label:         m.Label,
			DefaultEffort: m.DefaultEffort,
		}
		if ch.Label == "" && ch.ID != "" {
			ch.Label = ch.ID
		}
		if len(m.Efforts) > 0 {
			ch.Efforts = make([]agent.EffortOption, 0, len(m.Efforts))
			for _, lvl := range m.Efforts {
				if strings.TrimSpace(lvl) != "" {
					ch.Efforts = append(ch.Efforts, agent.EffortOption{Level: lvl, Label: lvl})
				}
			}
		}
		if def, ok := byID[m.ID]; ok {
			ch.IconKind = def.IconKind
			ch.ServiceTiers = def.ServiceTiers
			ch.ConfiguredTier = def.ConfiguredTier
			if len(ch.Efforts) > 0 && len(def.Efforts) > 0 {
				effByLvl := make(map[string]agent.EffortOption, len(def.Efforts))
				for _, ef := range def.Efforts {
					effByLvl[ef.Level] = ef
				}
				for i := range ch.Efforts {
					if dEff, ok := effByLvl[ch.Efforts[i].Level]; ok {
						ch.Efforts[i].Label = dEff.Label
					}
				}
			}
		}
		out = append(out, ch)
	}
	return out
}

func (a *App) createBotSelectableAgents(st *botsUIState) ([]modelOption, bool) {
	if st == nil || st.createHostURL == "" {
		return a.botSelectableAgents(), true
	}
	if !st.createRemoteAgentsLoaded {
		return nil, false
	}
	return remoteBotAgentsFromCatalog(st.createRemoteAgents), true
}

func (a *App) createBotModelsForProvider(st *botsUIState, prov Provider) []agent.ModelChoice {
	if prov == "" {
		return nil
	}
	if st == nil || st.createHostURL == "" {
		return a.modelsForWorkspace(prov, "")
	}
	for _, ag := range st.createRemoteAgents {
		if strings.TrimSpace(ag.ID) == "" {
			continue
		}
		if Provider(agent.ParseProvider(ag.ID)) == prov {
			if list := modelChoicesFromRemote(prov, ag.Models); len(list) > 0 {
				return list
			}
			break
		}
	}
	return agent.DefaultModels(agent.Provider(prov))
}

func (a *App) syncCreateBotRemoteAgent(st *botsUIState) {
	if st == nil || st.createHostURL == "" || !st.createRemoteAgentsLoaded {
		return
	}
	agents := remoteBotAgentsFromCatalog(st.createRemoteAgents)
	for _, opt := range agents {
		if opt.Provider == st.createProv {
			return
		}
	}
	// Reset model/effort/tier whenever switching away from an unavailable provider
	// so stale local or previous-host model IDs never leak into the new host.
	st.createModel = ""
	st.createEffort = ""
	st.createServiceTier = ""
	if len(agents) > 0 {
		st.createProv = agents[0].Provider
	} else {
		st.createProv = ""
	}
}

func (a *App) ensureCreateBotAgentDefaults(st *botsUIState) {
	if st != nil && st.createHostURL != "" {
		a.syncCreateBotRemoteAgent(st)
		return
	}
	agents := a.botSelectableAgents()
	valid := false
	for _, opt := range agents {
		if opt.Provider == st.createProv {
			valid = true
			break
		}
	}
	if !valid {
		pref := a.preferredAgent(agents)
		st.createProv = pref.Provider
		st.createModel = a.defaultModelIDFor(st.createProv)
		st.createEffort = a.defaultEffortFor(st.createProv)
		st.createServiceTier = ""
	}
}

func (a *App) createBotAgentModelDisplay(st *botsUIState) string {
	if st != nil && st.createHostURL != "" {
		if st.createRemoteAgentsLoading {
			return a.t("hosts.connecting")
		}
		if st.createProv == "" {
			return a.t("cli.noAvailableAgent")
		}
		name := providerDisplayName(st.createProv)
		if strings.TrimSpace(st.createModel) == "" {
			return name
		}
		baseLbl, effLbl := a.modelDisplayLabelFromChoices(a.createBotModelsForProvider(st, st.createProv), st.createModel, st.createEffort)
		if effLbl != "" {
			return name + " · " + baseLbl + " · " + effLbl
		}
		if baseLbl != "" {
			return name + " · " + baseLbl
		}
		return name + " · " + st.createModel
	}
	return a.botAgentModelDisplay(st.createProv, st.createModel, st.createEffort)
}

func (a *App) botAgentModelDisplay(prov Provider, modelID, effort string) string {
	if prov == "" {
		return a.t("bots.agentDefault")
	}
	name := providerDisplayName(prov)
	if strings.TrimSpace(modelID) == "" {
		return name
	}
	baseLbl, effLbl := a.modelDisplayLabel(prov, modelID, effort)
	if effLbl != "" {
		return name + " · " + baseLbl + " · " + effLbl
	}
	if baseLbl != "" {
		return name + " · " + baseLbl
	}
	return name + " · " + modelID
}

func (st *botsUIState) resetCreateHost(url string) {
	st.createHostURL = url
	st.createHostPick = false
	st.createRepoPick = false
	st.createRepoQuery = ui.NewSignal("")
	clear(st.createLinkedRepos)
	st.createRemoteRepos = nil
	st.createRemoteAgents = nil
	st.createRemoteAgentsLoaded = false
	st.createRemoteAgentsLoading = false
	st.createRemoteAgentsErr = ""
	st.createRepoToastOnErr = false
	st.createRepoRev++
}

func (a *App) createBotProjects(st *botsUIState) []Repo {
	if st.createHostURL != "" {
		return st.createRemoteRepos
	}
	return a.localBotProjects(nil)
}

func botProjectLabel(ref string) string {
	// The parent directory usually distinguishes projects with the same basename.
	if runes := []rune(ref); len(runes) > 30 {
		return "@…" + string(runes[len(runes)-28:])
	}
	return "@" + ref
}

func (a *App) localBotProjects(grants []string) []Repo {
	names := make(bots.RepoNames)
	for _, repo := range a.Repos {
		names.Add(repo.Name)
	}
	projects := make([]Repo, 0, len(a.Repos))
	for _, repo := range a.Repos {
		// A previously granted path must remain revocable if the other copy disappears.
		if repo.Path != "" && slices.Contains(grants, repo.Path) {
			repo.Name = repo.Path
		} else {
			repo.Name = names.Ref(repo.Name, repo.Path)
		}
		if repo.Name != "" {
			projects = append(projects, repo)
		}
	}
	return projects
}

func watchBotHostRev(host botHost) {
	if host != nil {
		if rev := host.rev(); rev != nil {
			rev.Get()
		}
	}
}

func (a *App) bumpBotHostRev(host botHost) {
	if host == nil || !host.isRemote() {
		a.markBots()
		return
	}
	if rev := host.rev(); rev != nil {
		bumpSig(rev)
	}
}

func activeBotForHost(host botHost, st *botsUIState) *bots.Bot {
	if host == nil || st == nil {
		return nil
	}
	if st.activeBotID != "" {
		if b := host.botByID(st.activeBotID); b != nil {
			return b
		}
	}
	if list := host.bots(); len(list) > 0 {
		return list[0]
	}
	return nil
}

func (a *App) existingBotHostForURL(url string) botHost {
	url = strings.TrimSpace(url)
	if url == "" {
		return a.localBotHost()
	}
	if rw := a.remoteSession(url); rw != nil && rw.botsHost != nil {
		return rw.botsHost
	}
	return nil
}

func (a *App) defaultCreateBotPermIdx(targetHost botHost, prov Provider) int {
	if targetHost == nil {
		return 0
	}
	choices, cur := a.botPermChoices(agent.Provider(prov), a.BotsDefaultPermission, targetHost.permissionOptions("", "", agent.Provider(prov)))
	for i, ch := range choices {
		if ch.canonical == cur {
			return i
		}
	}
	return 0
}

func (a *App) seedCreateBotRemoteFromHost(st *botsUIState, host botHost) {
	if st == nil || host == nil || !host.isRemote() {
		return
	}
	if catalog, ok := host.agentCatalog(); ok {
		st.createRemoteAgents = slices.Clone(catalog)
		st.createRemoteAgentsLoaded = true
	}
	if repos := host.repos(); repos != nil {
		st.createRemoteRepos = make([]Repo, 0, len(repos))
		for _, name := range repos {
			st.createRemoteRepos = append(st.createRemoteRepos, Repo{Name: name})
		}
	}
	if !st.createRemoteAgentsLoaded {
		if r := a.remoteSession(host.hostID()); r != nil {
			a.loadCreateBotRemoteMetadata(st, r.host, false)
		}
	}
}

func (a *App) selectCreateBotHost(st *botsUIState, host *remote.Host) {
	if a.ModelPicker.Open && a.ModelPicker.ForBots && a.ModelPicker.BotTarget == "create" {
		a.closeModelPicker()
	}
	activeHost := a.activeBotHost()
	if host == nil || host.URL == "" {
		if st.createHostURL != "" {
			st.resetCreateHost("")
			st.createProv = ""
			st.createModel = ""
			st.createEffort = ""
			st.createServiceTier = ""
			a.ensureCreateBotAgentDefaults(st)
			st.createPermIdx = a.defaultCreateBotPermIdx(a.localBotHost(), st.createProv)
		}
		st.createHostPick = false
		a.bumpBotHostRev(activeHost)
		return
	}
	if st.createHostURL != host.URL {
		st.resetCreateHost(host.URL)
		// Clear model/effort/tier immediately so local or previous-host values
		// never persist across hosts.
		st.createModel = ""
		st.createEffort = ""
		st.createServiceTier = ""
		// Never carry a local file avatar path onto a remote host.
		if strings.HasPrefix(st.createAvatar, "file:") {
			st.createAvatar = "penguin"
		}
		if st.avatarTab != nil && st.avatarTab.Peek() == 2 {
			st.avatarTab.Set(0)
		}
		if sess := a.hosts.sessions[host.URL]; sess != nil && sess.host == *host {
			if sess.botsHost != nil && len(sess.botsHost.snap.Agents) > 0 {
				st.createRemoteAgents = slices.Clone(sess.botsHost.snap.Agents)
				st.createRemoteAgentsLoaded = true
			} else if sess.bots != nil && len(sess.bots.snap.Agents) > 0 {
				st.createRemoteAgents = slices.Clone(sess.bots.snap.Agents)
				st.createRemoteAgentsLoaded = true
			} else if len(sess.snapshot.Agents) > 0 {
				st.createRemoteAgents = slices.Clone(sess.snapshot.Agents)
				st.createRemoteAgentsLoaded = true
			}
			if sess.botsHost != nil && sess.botsHost.loaded {
				st.createRemoteRepos = make([]Repo, 0, len(sess.botsHost.snap.Repos))
				for _, name := range sess.botsHost.snap.Repos {
					st.createRemoteRepos = append(st.createRemoteRepos, Repo{Name: name})
				}
			} else if sess.bots != nil && sess.bots.loaded {
				st.createRemoteRepos = make([]Repo, 0, len(sess.bots.snap.Repos))
				for _, name := range sess.bots.snap.Repos {
					st.createRemoteRepos = append(st.createRemoteRepos, Repo{Name: name})
				}
			}
		}
		if st.createRemoteAgentsLoaded {
			a.syncCreateBotRemoteAgent(st)
		} else {
			// Avoid showing a local-only agent while the remote host's catalog loads.
			st.createProv = ""
		}
		targetHost := a.existingBotHostForURL(host.URL)
		st.createPermIdx = a.defaultCreateBotPermIdx(targetHost, st.createProv)
		a.loadCreateBotRemoteMetadata(st, *host, false)
	}
	st.createHostPick = false
	a.bumpBotHostRev(activeHost)
}

func (a *App) loadCreateBotRemoteMetadata(st *botsUIState, host remote.Host, showErrToast bool) {
	// The same host can be selected again after switching away or reopening the form.
	st.createRepoRev++
	generation := st.createRepoRev
	st.createRemoteAgentsLoading = !st.createRemoteAgentsLoaded
	st.createRemoteAgentsErr = ""
	st.createRepoToastOnErr = showErrToast
	ownerHost := a.activeBotHost()
	baseCtx := a.lifecycleContext()
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer cancel()
		snap, err := host.BotsSnapshot(ctx)
		agents := snap.Agents
		var agentsErr error
		if err == nil && len(agents) == 0 {
			// Backward compatibility: older cove-serve hosts omit Agents from
			// /api/v1/bots/snapshot, so fall back to /api/v1/snapshot.
			wsSnap, wsErr := host.Snapshot(ctx)
			if wsErr == nil {
				agents = wsSnap.Agents
			} else {
				agentsErr = wsErr
			}
		}
		a.postOnUI(func() {
			if !st.createOpen.Peek() || st.createRepoRev != generation {
				return
			}
			st.createRemoteAgentsLoading = false
			if err != nil {
				st.createRepoPick = false
				if !st.createRemoteAgentsLoaded {
					st.createRemoteAgentsErr = err.Error()
				}
				if st.createRepoToastOnErr {
					a.showToast(err.Error())
				}
			} else {
				st.createRemoteRepos = make([]Repo, 0, len(snap.Repos))
				for _, name := range snap.Repos {
					st.createRemoteRepos = append(st.createRemoteRepos, Repo{Name: name})
				}
				if len(agents) > 0 || agentsErr == nil {
					st.createRemoteAgents = slices.Clone(agents)
					st.createRemoteAgentsLoaded = true
					st.createRemoteAgentsErr = ""
					a.syncCreateBotRemoteAgent(st)
					st.createPermIdx = a.defaultCreateBotPermIdx(a.existingBotHostForURL(st.createHostURL), st.createProv)
				} else if !st.createRemoteAgentsLoaded {
					st.createRemoteAgents = nil
					st.createRemoteAgentsErr = agentsErr.Error()
				}
			}
			st.createRepoToastOnErr = false
			a.bumpBotHostRev(ownerHost)
			if a.ModelPicker.Open && a.ModelPicker.ForBots && a.ModelPicker.BotTarget == "create" {
				a.markOverlays()
			}
		})
	}()
}

func (a *App) openCreateBotModal() {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.createTplID = ""
	st.createAvatar = "penguin"
	st.createAvatarPick = false
	targetURL := ""
	if host != nil {
		targetURL = host.hostID()
	}
	st.resetCreateHost(targetURL)
	if a.ModelPicker.Open && a.ModelPicker.ForBots {
		a.closeModelPicker()
	}
	st.createName.Set("")
	st.createPurpose.Set("")
	st.templatesOpen.Set(false)
	st.createOpen.Set(true)
	if host != nil && host.isRemote() {
		a.seedCreateBotRemoteFromHost(st, host)
	}
	a.ensureCreateBotAgentDefaults(st)
	st.createPermIdx = a.defaultCreateBotPermIdx(host, st.createProv)
	a.bumpBotHostRev(host)
}

func (a *App) openCreateBotFromTemplate(tpl bots.BotTemplate) {
	host := a.activeBotHost()
	if _, ok := host.(botTemplatesHost); !ok {
		return
	}
	st := a.activeBotsState()
	st.createTplID = tpl.ID
	st.createAvatar = tpl.Avatar
	st.createAvatarPick = false
	st.resetCreateHost(host.hostID())
	if a.ModelPicker.Open && a.ModelPicker.ForBots {
		a.closeModelPicker()
	}
	st.createName.Set(tpl.Name)
	st.createPurpose.Set(tpl.Desc)
	a.ensureCreateBotAgentDefaults(st)
	st.createPermIdx = a.defaultCreateBotPermIdx(host, st.createProv)
	st.templatesOpen.Set(false)
	st.createOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) openBotTemplatesModal() {
	host := a.activeBotHost()
	if _, ok := host.(botTemplatesHost); !ok {
		return
	}
	st := a.activeBotsState()
	st.createOpen.Set(false)
	st.tplSearch.Set("")
	st.tplCategory = ""
	if st.tplSelectedID == "" {
		st.tplSelectedID = "pr-reviewer"
	}
	if st.tplListScroll != nil {
		st.tplListScroll.ScrollTo(0, 0)
	}
	if st.tplDetailScroll != nil {
		st.tplDetailScroll.ScrollTo(0, 0)
	}
	st.templatesOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) openAddConnectorModal() {
	host := a.activeBotHost()
	st := a.activeBotsState()
	cancelConnectorOAuth(st)
	st.connectorSearch.Set("")
	st.connectorCategory = ""
	st.connectorConfiguring = ""
	st.connectorEditingID = ""
	st.connectorURL.Set("")
	st.connectorCustomName.Set("")
	st.connectorToken.Set("")
	st.connectorAppID.Set("")
	st.connectorMode.Set(0)
	_, hasAdv := host.(botAdvancedConnectorsHost)
	st.connectorShowAdvanced = !hasAdv
	st.connectorOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) openEditConnectorModal(b *bots.Bot, c bots.ConnectorConfig) {
	if b == nil {
		return
	}
	host := a.activeBotHost()
	st := a.activeBotsState()
	cancelConnectorOAuth(st)
	st.connectorSearch.Set("")
	st.connectorCategory = ""
	st.connectorOpen.Set(true)
	for _, meta := range bots.ConnectorCatalog() {
		if meta.Kind == c.Kind {
			a.prepareConnectorForm(st, b, meta, c.ID)
			return
		}
	}
	a.bumpBotHostRev(host)
}

func (a *App) prepareConnectorForm(st *botsUIState, b *bots.Bot, meta bots.ConnectorMeta, editingID string) {
	host := a.activeBotHost()
	_, hasAdv := host.(botAdvancedConnectorsHost)
	cancelConnectorOAuth(st)
	editingID = strings.TrimSpace(editingID)
	st.connectorSelected = meta.Kind
	st.connectorConfiguring = meta.Kind
	st.connectorEditingID = editingID
	// Hosts without advanced connector support always open directly in manual mode.
	st.connectorShowAdvanced = !hasAdv
	st.connectorCLIBusy = false
	st.connectorMode.Set(0)
	st.connectorCLIBins = map[string]bool{}
	if hasAdv && len(meta.CLIs) > 0 {
		st.connectorCLIBins[meta.CLIs[0].Binary] = true
	}
	st.connectorMCPPresets = map[string]bool{}
	st.connectorPresetTokens = map[string]*ui.Signal[string]{}
	if hasAdv {
		for _, p := range meta.MCPPresets {
			st.connectorPresetTokens[strings.TrimSpace(p.URL)] = ui.NewSignal("")
		}
	}
	st.connectorToken.Set("")
	st.connectorAppID.Set("")
	if bots.IsMultiInstanceConnectorKind(meta.Kind) {
		st.connectorCustomName.Set("")
	} else {
		st.connectorCustomName.Set(a.botConnectorName(meta.Kind))
	}
	st.connectorMCPTransport.Set(0)
	st.connectorMCPCmd.Set("")
	st.connectorMCPArgs.Set("")
	defURL := meta.DefaultMCPURL
	existingIsCLI := false

	var existing bots.ConnectorConfig
	hasExisting := false
	if b != nil {
		if bots.IsMultiInstanceConnectorKind(meta.Kind) {
			// Only prefill an existing multi-instance Custom MCP when explicitly editing one;
			// adding from the catalog or "+ Add by URL" always starts a fresh entry.
			if editingID != "" {
				for _, ec := range b.Connectors {
					if ec.Kind == meta.Kind && ec.Key() == editingID {
						existing = ec
						hasExisting = true
						break
					}
				}
			}
		} else {
			for _, ec := range b.Connectors {
				if ec.Kind == meta.Kind {
					existing = ec
					hasExisting = true
					break
				}
			}
		}
	}

	if hasExisting {
		presetURLs := map[string]bool{}
		if hasAdv {
			for _, p := range meta.MCPPresets {
				presetURLs[strings.TrimSpace(p.URL)] = true
			}
		}
		var customURLs []string
		for _, u := range bots.MCPURLsFromConfig(existing) {
			if hasAdv && presetURLs[u] {
				st.connectorMCPPresets[u] = true
			} else {
				customURLs = append(customURLs, u)
			}
		}
		if len(customURLs) > 0 {
			defURL = strings.Join(customURLs, ", ")
		} else if len(st.connectorMCPPresets) > 0 {
			defURL = ""
		}
		if aid := existing.Settings["app_id"]; aid != "" {
			st.connectorAppID.Set(aid)
		}
		if nm := existing.Settings["name"]; nm != "" {
			st.connectorCustomName.Set(nm)
		}
		if hasAdv && bots.IsCLIConnector(existing) && len(meta.CLIs) > 0 {
			existingIsCLI = true
			st.connectorMode.Set(1)
			st.connectorCLIBins = map[string]bool{}
			for _, bin := range bots.CLIBinariesFromConfig(existing) {
				st.connectorCLIBins[bin] = true
			}
			if meta.AuthMode == bots.ConnectorAuthOAuth || meta.AuthMode == bots.ConnectorAuthLocalCLI {
				st.connectorShowAdvanced = true
			}
		} else if strings.EqualFold(existing.Settings["transport"], "stdio") || strings.TrimSpace(existing.Settings["command"]) != "" {
			st.connectorMCPTransport.Set(1)
			st.connectorMCPCmd.Set(existing.Settings["command"])
			st.connectorMCPArgs.Set(existing.Settings["args"])
		}
	} else if hasAdv && defURL != "" && len(meta.MCPPresets) > 0 {
		// If the connector's default MCP URL is one of its presets (e.g. Cloudflare / Datadog US1),
		// pre-check that preset instead of duplicating it into the custom URL field.
		for _, p := range meta.MCPPresets {
			if strings.TrimSpace(p.URL) == strings.TrimSpace(defURL) {
				st.connectorMCPPresets[strings.TrimSpace(p.URL)] = true
				defURL = ""
				break
			}
		}
	}
	st.connectorURL.Set(defURL)
	if hasAdv && len(meta.CLIs) > 0 {
		a.probeConnectorCLIsAsync(meta.Kind, existingIsCLI)
	}
	a.bumpBotHostRev(host)
}

func (a *App) openImportBotModal() {
	host := a.activeBotHost()
	if _, ok := host.(botImportHost); !ok {
		return
	}
	st := a.activeBotsState()
	st.templatesOpen.Set(false)
	st.createOpen.Set(false)
	st.importOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) openMoveWorktreeModal(botID, workerID string) {
	host := a.activeBotHost()
	if _, ok := host.(botMoveWorkerHost); !ok {
		return
	}
	st := a.activeBotsState()
	st.moveWtBotID = botID
	st.moveWtWorkerID = workerID
	st.moveWtOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) openSimInboundModal() {
	host := a.activeBotHost()
	if _, ok := host.(botSimulateHost); !ok {
		return
	}
	st := a.activeBotsState()
	st.simOpen.Set(true)
	a.bumpBotHostRev(host)
}

// renderBotsModals mounts all Bots dialogs & floating menus outside the split layout tree.
func (a *App) renderBotsModals(pal components.Palette) {
	ui.DynamicOn(func() string {
		if a.hosts.current != nil {
			if r := a.hosts.current.Get(); r != nil {
				return r.host.URL
			}
		}
		return ""
	}, func(_ string) {
		host := a.activeBotHost()
		st := a.activeBotsState()
		a.renderBotsNewMenuPopover(pal, host, st)
		a.renderBotsContextMenuPopover(pal, host, st)
		a.renderBotPermPickerPopover(pal, host, st)
		a.renderCreateBotModal(pal, host, st)
		a.renderCreateBotAvatarPopover(pal, host, st)
		a.renderCreateBotHostPopover(pal, host, st)
		a.renderCreateBotRepoPopover(pal, host, st)
		a.renderCreateGroupModal(pal, host, st)
		a.renderBotTemplatesModal(pal, host, st)
		a.renderAddConnectorModal(pal, host, st)
		a.renderImportBotModal(pal, host, st)
		a.renderMoveWorktreeModal(pal, host, st)
		a.renderSimInboundModal(pal, host, st)
		a.renderDeleteBotOrGroupModal(pal, host, st)
		a.renderAutomationModal(pal, host, st)
		a.renderEditBotAvatarModal(pal, host, st)
		a.renderBotEditorModal(pal, st)
	})
}

func (a *App) openAutomationModal(existing *bots.Automation) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.newMenuOpen = false
	st.ctxMenuKind = ""
	st.ctxMenuID = ""
	if existing == nil {
		st.autoEditID = ""
		st.autoMode = "weekdays"
		st.autoDay = 1
		st.autoEventSource = bots.EventGitHubReviewRequested
		st.autoEventFilter.Set("")
		st.autoTitle.Set("")
		st.autoTime.Set("09:00")
		st.autoCron.Set("0 9 * * 1-5")
		st.autoOnceBy.Set("+30m")
		st.autoPrecheck.Set("")
		st.autoSilentWhenOK.Set(false)
		st.autoPrompt.Set("")
	} else {
		st.autoEditID = existing.ID
		st.autoTitle.Set(existing.Title)
		st.autoPrecheck.Set(existing.Precheck)
		st.autoSilentWhenOK.Set(existing.SilentWhenOK)
		st.autoPrompt.Set(existing.Prompt)
		st.autoEventSource = bots.EventGitHubReviewRequested
		st.autoEventFilter.Set(existing.EventFilter)
		if strings.TrimSpace(existing.EventSource) != "" {
			st.autoMode = "event"
			st.autoEventSource = existing.EventSource
		} else if existing.Once {
			st.autoMode = "once"
			if !existing.RunAt.IsZero() {
				st.autoOnceBy.Set(existing.RunAt.Local().Format("2006-01-02 15:04"))
			} else {
				st.autoOnceBy.Set("+30m")
			}
		} else {
			st.autoMode = "cron"
			st.autoCron.Set(existing.CronExpr)
			st.autoTime.Set("09:00")
		}
	}
	st.autoOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) renderAutomationModal(pal components.Palette, host botHost, st *botsUIState) {
	components.Modal(pal, st.autoOpen, 520, "", func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			b := activeBotForHost(host, st)
			if b == nil {
				return
			}
			isEdit := st.autoEditID != ""
			titleText := a.t("bots.auto.createTitle")
			if isEdit {
				titleText = a.t("bots.auto.editTitle")
			}

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(titleText).Style(
					s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
				)
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("auto-modal-x").OnClick(func() {
					st.autoOpen.Set(false)
				})
			})

			components.ModalFields(func() {
				ui.Text(a.t("bots.auto.titleLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				components.TextField(pal, "auto-modal-title", st.autoTitle, a.t("bots.auto.titlePlaceholder"))

				ui.Text(a.t("bots.auto.modeLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				modes := []struct {
					id  string
					key string
				}{
					{"weekdays", "bots.auto.modeWeekdays"},
					{"daily", "bots.auto.modeDaily"},
					{"hourly", "bots.auto.modeHourly"},
					{"weekly", "bots.auto.modeWeekly"},
					{"once", "bots.auto.modeOnce"},
					{"event", "bots.auto.modeEvent"},
					{"cron", "bots.auto.modeCron"},
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
					for _, m := range modes {
						mode := m
						active := st.autoMode == mode.id
						pill := ui.ButtonBase().Key("auto-mode-"+mode.id).Label(a.t(mode.key)).Style(
							s.Padding(5, 11), s.Radius(components.RadiusPill), s.Cursor(s.CursorPointer), components.HoverTransition,
						).OnClick(func() {
							st.autoMode = mode.id
							a.bumpBotHostRev(host)
						})
						fg := pal.TextSecondary
						if active {
							pill.Style(s.Background(pal.PrimaryBg))
							fg = pal.PrimaryText
						} else {
							pill.Style(s.Background(pal.SurfaceMuted), s.Hover(s.Background(pal.SurfaceHover)))
						}
						pill.Children(func() {
							ui.Text(a.t(mode.key)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
						})
					}
				})

				switch st.autoMode {
				case "event":
					ui.Text(a.t("bots.auto.eventSourceLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					evOpts := []struct {
						id  string
						key string
					}{
						{bots.EventGitHubReviewRequested, "bots.auto.eventGHReview"},
						{bots.EventGitHubCIFailed, "bots.auto.eventGHCI"},
						{bots.EventLinearAssigned, "bots.auto.eventLinear"},
					}
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
						for _, optItem := range evOpts {
							opt := optItem
							sel := st.autoEventSource == opt.id
							btn := ui.ButtonBase().Key("auto-ev-"+opt.id).Label(a.t(opt.key)).Style(
								s.Padding(5, 10), s.Radius(8), s.BorderWidth(1), s.Cursor(s.CursorPointer), components.HoverTransition,
							).OnClick(func() {
								st.autoEventSource = opt.id
								a.bumpBotHostRev(host)
							})
							fg := pal.TextSecondary
							if sel {
								btn.Style(s.Background(pal.PrimaryBg), s.BorderColor(pal.PrimaryBg))
								fg = pal.PrimaryText
							} else {
								btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
							}
							btn.Children(func() {
								ui.Text(a.t(opt.key)).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
							})
						}
					})
					ui.Text(a.t("bots.auto.eventFilterLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					components.TextField(pal, "auto-modal-evfilter", st.autoEventFilter, "owner/repo")
				case "once":
					ui.Text(a.t("bots.auto.onceLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					components.TextField(pal, "auto-modal-once", st.autoOnceBy, "+30m / 2026-12-14 20:00")
				case "cron":
					ui.Text(a.t("bots.auto.cronLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					components.TextField(pal, "auto-modal-cron", st.autoCron, "0 9 * * 1-5")
				default:
					if st.autoMode == "weekly" {
						days := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
						ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Children(func() {
							for idx, d := range days {
								di := idx
								lbl := d
								sel := st.autoDay == di
								btn := ui.ButtonBase().Key("auto-day-"+lbl).Label(lbl).Style(
									s.Padding(4, 9), s.Radius(8), s.BorderWidth(1), s.Cursor(s.CursorPointer),
								).OnClick(func() {
									st.autoDay = di
									a.bumpBotHostRev(host)
								})
								fg := pal.TextSecondary
								if sel {
									btn.Style(s.Background(pal.PrimaryBg), s.BorderColor(pal.PrimaryBg))
									fg = pal.PrimaryText
								} else {
									btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border))
								}
								btn.Children(func() {
									ui.Text(lbl).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(fg))
								})
							}
						})
					}
					ui.Text(a.t("bots.auto.timeLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
					components.TextField(pal, "auto-modal-time", st.autoTime, "09:00")
				}

				ui.Text(a.t("bots.auto.precheckLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				components.TextField(pal, "auto-modal-precheck", st.autoPrecheck, "gh pr list --json number -q .[0].number")

				a.renderBotPrompt(pal, "auto-modal-prompt", st.autoPrompt, "bots.auto.promptLabel", "bots.auto.promptPlaceholder")

				a.renderAutoSilentToggle(pal, "auto-modal-silent", st.autoSilentWhenOK)
			})

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
				ui.Box().Children(func() {
					if isEdit {
						components.GhostButton(pal, a.t("bots.auto.deleteBtn"), icons.trash, pal.Danger, false).Key("auto-modal-delete").OnClick(func() {
							delTitle := strings.TrimSpace(st.autoTitle.Peek())
							host.deleteAutomation(b.ID, st.autoEditID, func() {
								st.autoOpen.Set(false)
								a.showToast(a.tf("bots.auto.toastDeleted", map[string]any{"title": delTitle}))
							})
						})
					}
				})
				ui.Row().Style(s.Gap(8)).Children(func() {
					components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("auto-modal-cancel").OnClick(func() {
						st.autoOpen.Set(false)
					})
					components.PrimaryButton(pal, a.t("bots.auto.saveBtn"), icons.check).Key("auto-modal-save").OnClick(func() {
						name := strings.TrimSpace(st.autoTitle.Peek())
						prompt := strings.TrimSpace(st.autoPrompt.Peek())
						if name == "" {
							name = truncateRunes(prompt, 40)
						}
						if name == "" {
							a.showToast(a.tf("bots.auto.toastInvalid", map[string]any{"err": "title required"}))
							return
						}
						if prompt == "" {
							prompt = name
						}
						precheck := strings.TrimSpace(st.autoPrecheck.Peek())
						au := bots.Automation{
							Title:        name,
							Prompt:       prompt,
							Precheck:     precheck,
							SilentWhenOK: st.autoSilentWhenOK.Peek(),
							Enabled:      true,
						}
						if st.autoMode == "event" {
							src, label, ok := bots.NormalizeEventSource(st.autoEventSource)
							if !ok {
								a.showToast(a.tf("bots.auto.toastInvalid", map[string]any{"err": "unsupported event source"}))
								return
							}
							au.Trigger = "Event"
							au.EventSource = src
							au.EventFilter = strings.TrimSpace(st.autoEventFilter.Peek())
							au.Schedule = label
							if au.EventFilter != "" {
								au.Schedule += " (" + au.EventFilter + ")"
							}
						} else if st.autoMode == "once" {
							runAt, err := bots.ParseOneShotTime(st.autoOnceBy.Peek(), time.Now())
							if err != nil {
								a.showToast(a.tf("bots.auto.toastInvalid", map[string]any{"err": err.Error()}))
								return
							}
							au.Trigger = "Once"
							au.Once = true
							au.RunAt = runAt
							au.Schedule = "Once · " + runAt.Local().Format("2006-01-02 15:04")
						} else {
							trig := st.autoMode
							if st.autoMode == "cron" {
								trig = strings.TrimSpace(st.autoCron.Peek())
							}
							cronExpr, label, err := bots.ParseSchedulePreset(trig, st.autoTime.Peek(), st.autoDay)
							if err != nil {
								a.showToast(a.tf("bots.auto.toastInvalid", map[string]any{"err": err.Error()}))
								return
							}
							au.Trigger = "Schedule"
							au.CronExpr = cronExpr
							au.Schedule = label
						}
						onSaved := func(_ bots.Automation) {
							st.autoOpen.Set(false)
							a.showToast(a.tf("bots.auto.toastSaved", map[string]any{"title": au.Title}))
						}
						if isEdit {
							host.updateAutomation(b.ID, st.autoEditID, au, onSaved)
						} else {
							host.addAutomation(b.ID, au, onSaved)
						}
					})
				})
			})
		})
	})
}

func (a *App) renderAutoSilentToggle(pal components.Palette, key string, sig *ui.Signal[bool]) {
	components.Inset(pal).Style(s.Padding(9, 12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(a.t("bots.auto.silentLabel")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
				ui.Text(a.t("bots.auto.silentDesc")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
			})
			components.Switch(pal, key, sig, a.t("bots.auto.silentLabel"), nil)
		})
	})
}

func (a *App) openCreateGroupModal() {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.newMenuOpen = false
	st.ctxMenuKind = ""
	st.createGroupName.Set("")
	st.createGroupMode = 0
	st.createGroupMembers = map[string]bool{}
	for i, b := range host.bots() {
		if i < 2 {
			st.createGroupMembers[b.ID] = true
		}
	}
	st.createGroupOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) renderCreateGroupModal(pal components.Palette, host botHost, st *botsUIState) {
	components.Modal(pal, st.createGroupOpen, 460, "", func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			botsList := host.bots()
			submitGroup := func() {
				var members []string
				for _, b := range botsList {
					if st.createGroupMembers[b.ID] {
						members = append(members, b.ID)
					}
				}
				name := strings.TrimSpace(st.createGroupName.Peek())
				if name == "" {
					name = a.t("bots.defaultGroupName")
				}
				mode := "mention"
				if st.createGroupMode == 1 && len(members) > 0 {
					mode = members[0]
				}
				host.createGroup(name, members, mode, func(grp bots.BotGroup) {
					st.createGroupOpen.Set(false)
					st.viewKind = botViewGroup
					st.activeGrpID = grp.ID
					st.newMenuOpen = false
					if a.activePage != "bots" {
						a.setActivePage("bots")
					} else {
						a.bumpBotHostRev(host)
					}
					a.showToast(a.tf("bots.toastGroupCreated", map[string]any{"name": grp.Name}))
				})
			}

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(a.t("bots.modal.createGroupTitle")).Style(
					s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
				)
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("create-grp-x").OnClick(func() {
					st.createGroupOpen.Set(false)
				})
			})

			components.TextField(pal, "create-grp-name", st.createGroupName, a.t("bots.modal.groupNamePlaceholder")).
				OnSubmit(submitGroup)

			ui.Text(a.t("bots.modal.groupMembersLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				for _, botItem := range botsList {
					b := botItem
					sel := st.createGroupMembers[b.ID]
					chip := ui.ButtonBase().Key("grp-pick-bot-"+b.ID).Label(b.Name).Style(
						s.Padding(5, 10), s.Radius(components.RadiusPill), s.BorderWidth(1),
						s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer), components.HoverTransition,
					).OnClick(func() {
						st.createGroupMembers[b.ID] = !sel
						a.bumpBotHostRev(host)
					})
					if sel {
						chip.Style(s.Background(pal.SurfaceActive), s.BorderColor(pal.BorderStrong))
					} else {
						chip.Style(s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
					}
					chip.Children(func() {
						a.renderBotAvatar(pal, b.Avatar, 18, nil)
						ui.Text(b.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						if sel {
							ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
						}
					})
				}
			})

			ui.Text(a.t("bots.modal.groupRoutingLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
			ui.Row().Style(s.Gap(8)).Children(func() {
				modeLabels := []string{a.t("bots.groupModeMention"), a.t("bots.groupModeCoordinator")}
				for idx, lbl := range modeLabels {
					i := idx
					active := st.createGroupMode == i
					btn := ui.ButtonBase().Key("grp-mode-opt-"+string(rune('0'+i))).Label(lbl).Style(
						s.Padding(6, 11), s.Radius(10), s.BorderWidth(1), s.Cursor(s.CursorPointer),
					).OnClick(func() {
						st.createGroupMode = i
						a.bumpBotHostRev(host)
					})
					if active {
						btn.Style(s.Background(pal.SurfaceActive), s.BorderColor(pal.BorderStrong))
					} else {
						btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
					}
					btn.Children(func() {
						ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					})
				}
			})

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("create-grp-cancel").OnClick(func() {
					st.createGroupOpen.Set(false)
				})
				components.PrimaryButton(pal, a.t("bots.modal.createGroupBtn"), icons.check).Key("create-grp-submit").OnClick(submitGroup)
			})
		})
	})
}

type botPermChoice struct {
	canonical, label, desc string
	danger                 bool
}

func (a *App) botPermChoices(prov agent.Provider, raw string, modes []agent.PermissionOption) ([]botPermChoice, string) {
	if !agent.UsesWorkspaceModes(prov) {
		return []botPermChoice{
			{"Ask for approval", a.botPermissionLabel("Ask for approval"), a.t("bots.perm.askDesc"), false},
			{"Accept edits", a.botPermissionLabel("Accept edits"), a.t("bots.perm.acceptEditsDesc"), false},
			{"Approve for me", a.botPermissionLabel("Approve for me"), a.t("bots.perm.autoDesc"), false},
			{"Full access", a.botPermissionLabel("Full access"), a.t("bots.perm.fullDesc"), true},
		}, raw
	}
	selected := bots.ParsePermissionMode(prov, raw)
	options := agent.WorkspacePermissions(prov, modes)
	if len(options) == 0 {
		options = agent.PermissionChoices(prov)
	}
	var choices []botPermChoice
	for _, opt := range options {
		id, label, desc := string(opt.ID), opt.Label, opt.Description
		if opt.LabelKey != "" {
			label, desc = a.t(opt.LabelKey), a.t(opt.DescKey)
		}
		if opt.ID == agent.ModeOpenCodeAllowAll {
			id = "Full access"
		}
		if opt.ID == selected {
			raw = id
		}
		choices = append(choices, botPermChoice{id, label, desc, opt.Danger})
	}
	return choices, raw
}

func (st *botsUIState) permissionWorkspace() (agent.Provider, string, string) {
	if st.permPickerForSettings || st.mgr == nil {
		return "", "", ""
	}
	b := st.mgr.BotByID(st.permPickerBotID)
	if b == nil {
		return "", "", ""
	}
	dir := st.mgr.Store().BotDir(b.Slug)
	if st.viewKind == botViewWorker {
		for _, w := range b.Workers {
			if w.ID == st.activeWkID && w.WorktreePath != "" {
				dir = w.WorktreePath
				break
			}
		}
	}
	return agent.ParseProvider(b.Provider), dir, b.PermissionMode
}

func (a *App) openBotPermPicker(botID string, forSettings bool, anchor ui.Rect) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	st.newMenuOpen = false
	st.ctxMenuKind = ""
	if a.ModelPicker.Open && a.ModelPicker.ForBots {
		a.closeModelPicker()
	}
	if st.permPickerOpen && st.permPickerForSettings == forSettings && st.permPickerBotID == botID {
		st.permPickerOpen = false
		a.bumpBotHostRev(host)
		return
	}
	st.permPickerOpen = true
	st.permPickerForSettings = forSettings
	st.permPickerBotID = botID
	st.permPickerAnchor = anchor
	if !forSettings && botID != "__create__" && !host.isRemote() {
		if prov, dir, _ := st.permissionWorkspace(); agent.UsesWorkspaceModes(prov) {
			a.refreshWorkspaceModes(Provider(prov), dir)
		}
	}
	a.bumpBotHostRev(host)
}

func (a *App) renderBotPermPickerPopover(pal components.Palette, host botHost, st *botsUIState) {
	ui.Dynamic(func() {
		watchBotHostRev(host)
		if !st.permPickerOpen {
			return
		}
		dismiss := func() {
			st.permPickerOpen = false
			a.bumpBotHostRev(host)
		}
		var prov agent.Provider
		var raw string
		var modes []agent.PermissionOption
		isCreatePicker := !st.permPickerForSettings && st.permPickerBotID == "__create__"
		switch {
		case st.permPickerForSettings:
			raw = a.BotsDefaultPermission
			if raw == "" {
				raw = botPermissionModes[0]
			}
			modes = host.permissionOptions("", "", prov)
		case isCreatePicker:
			prov = agent.Provider(st.createProv)
			if targetHost := a.existingBotHostForURL(st.createHostURL); targetHost != nil {
				modes = targetHost.permissionOptions("", "", prov)
			}
		default:
			if b := host.botByID(st.permPickerBotID); b != nil {
				prov = agent.ParseProvider(b.Provider)
				raw = b.PermissionMode
			}
			if raw == "" {
				raw = botPermissionModes[0]
			}
			modes = host.permissionOptions(st.permPickerBotID, "", prov)
		}
		choices, curMode := a.botPermChoices(prov, raw, modes)
		if isCreatePicker && len(choices) > 0 {
			idx := st.createPermIdx
			if idx < 0 || idx >= len(choices) {
				idx = 0
			}
			curMode = choices[idx].canonical
		}

		a.renderBotPermissionMenu(pal, st.permPickerAnchor, choices, curMode, dismiss, func(opt botPermChoice) {
			st.permPickerOpen = false
			switch {
			case st.permPickerForSettings:
				a.BotsDefaultPermission = opt.canonical
				a.savePreferences()
				a.markSettings()
				a.bumpBotHostRev(host)
			case isCreatePicker:
				for i, ch := range choices {
					if ch.canonical == opt.canonical {
						st.createPermIdx = i
						break
					}
				}
				a.bumpBotHostRev(host)
			case st.permPickerBotID != "":
				host.setPermissionMode(st.permPickerBotID, opt.canonical, func() {
					a.showToast(a.tf("bots.toastPermUpdated", map[string]any{"mode": opt.label}))
				})
				a.bumpBotHostRev(host)
			default:
				a.bumpBotHostRev(host)
			}
		})
	})
}

func (a *App) renderBotPermissionMenu(pal components.Palette, anchor ui.Rect, choices []botPermChoice, curMode string, dismiss func(), apply func(botPermChoice)) {
	const cardW float32 = 324
	const estH float32 = 354
	const pad float32 = 12
	const gap float32 = 6
	winBounds := a.currentWinBounds()
	rawX := anchor.X
	if anchor.W > 0 && winBounds.W > 0 && rawX+cardW+pad > winBounds.W {
		rawX = anchor.X + anchor.W - cardW
	}
	rawY := anchor.Y + anchor.H + gap
	if winBounds.H > 0 && rawY+estH+pad > winBounds.H && anchor.Y >= estH+gap+pad {
		rawY = anchor.Y - gap - estH
	}
	px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)

	ui.Overlay(func() {
		layer := ui.Box().Key("bot-perm-pop-layer").Modal().
			OverlayShortcut(0, ui.KeyEscape, dismiss).
			Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(115))
		layer.Children(func() {
			components.MenuBackdrop("bot-perm-pop-backdrop", 115, dismiss).Label("Dismiss permission picker")
			card := components.MenuCard(pal, "bot-perm-pop-card", px, py, cardW, 116)
			card.Style(s.Padding(8), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(2, 6, 4, 6), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Icon(icons.shield).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					ui.Text(a.t("bots.permissionMode")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
				})
				ui.ScrollView().Key("bot-perm-scroll").Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						for _, ch := range choices {
							opt := ch
							selected := curMode == opt.canonical
							lbl := opt.label
							desc := opt.desc
							rowAttrs := []s.Attr{
								s.Width(s.Fill), s.Padding(8, 10), s.Radius(9),
								s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8),
								s.Cursor(s.CursorPointer), components.HoverTransition,
							}
							if selected {
								rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
							} else {
								rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
							}
							row := ui.ButtonBase().Key("bot-perm-opt-" + opt.canonical).Label(lbl).Style(rowAttrs...).OnClick(func() {
								apply(opt)
							})
							row.Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									titleCol := pal.Text
									if opt.danger {
										titleCol = pal.Danger
									}
									ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(titleCol), s.SingleLine(true))
									if desc != "" {
										ui.Text(desc).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
									}
								})
								if selected {
									checkCol := pal.Success
									if opt.danger {
										checkCol = pal.Danger
									}
									ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(checkCol), s.NoShrink(true))
								}
							})
						}
					})
				})
			})
		})
	})
}

func (a *App) renderBotsNewMenuPopover(pal components.Palette, host botHost, st *botsUIState) {
	ui.Dynamic(func() {
		watchBotHostRev(host)
		// Bots popovers mount at the root overlay layer, so gate them on the
		// Bots page to keep them from floating over Settings or other views.
		if !st.newMenuOpen || a.sig.activePage.Get() != "bots" || a.sig.showSettings.Get() {
			return
		}
		_, hasTemplates := host.(botTemplatesHost)
		_, hasImport := host.(botImportHost)
		_, hasSimulate := host.(botSimulateHost)
		dismiss := func() {
			st.newMenuOpen = false
			a.bumpBotHostRev(host)
		}
		const (
			menuW float32 = 244
			menuH float32 = 216
		)
		anchor := st.newMenuAnchor
		// Align the popover's right edge with the "+ New" button's right edge, directly below it.
		rawX := anchor.X + anchor.W - menuW
		rawY := anchor.Y + anchor.H + 6
		if anchor.W <= 0 {
			rawX = 76
			rawY = 88
		}
		x, y := components.ClampPosition(rawX, rawY, menuW, menuH, 12, a.currentWinBounds())
		ui.Overlay(func() {
			ui.Box().Key("bots-new-menu-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(90)).
				Children(func() {
					components.MenuBackdrop("bots-new-menu-backdrop", 90, dismiss)
					components.MenuCard(pal, "bots-new-menu-card", x, y, menuW, 100).Children(func() {
						components.MenuItem(pal, "bots-menu-new-bot", icons.bot, a.t("bots.menu.newBot"), "", nil).OnClick(func() {
							st.newMenuOpen = false
							a.openCreateBotModal()
						})
						if hasTemplates {
							components.MenuItem(pal, "bots-menu-templates", icons.sparkles, a.t("bots.menu.templates"), "", nil).OnClick(func() {
								st.newMenuOpen = false
								a.openBotTemplatesModal()
							})
						}
						components.MenuItem(pal, "bots-menu-new-group", icons.chatIcon, a.t("bots.menu.newGroup"), "", nil).OnClick(func() {
							st.newMenuOpen = false
							a.openCreateGroupModal()
						})
						if hasImport || hasSimulate {
							components.MenuDivider(pal)
						}
						if hasImport {
							components.MenuItem(pal, "bots-menu-import", icons.refresh, a.t("bots.menu.import"), "", nil).OnClick(func() {
								st.newMenuOpen = false
								a.openImportBotModal()
							})
						}
						if hasSimulate {
							components.MenuItem(pal, "bots-menu-sim", icons.sparkles, a.t("bots.menu.simulate"), "", nil).OnClick(func() {
								st.newMenuOpen = false
								a.openSimInboundModal()
							})
						}
					})
				})
		})
	})
}

func (a *App) renderBotsContextMenuPopover(pal components.Palette, host botHost, st *botsUIState) {
	ui.Dynamic(func() {
		watchBotHostRev(host)
		if st.ctxMenuKind == "" || st.ctxMenuID == "" || a.sig.activePage.Get() != "bots" || a.sig.showSettings.Get() {
			return
		}
		dismiss := func() {
			st.ctxMenuKind = ""
			st.ctxMenuID = ""
			a.bumpBotHostRev(host)
		}
		const (
			menuW float32 = 200
			menuH float32 = 96
		)
		anchor := st.ctxMenuAnchor
		x, y := components.ClampPosition(anchor.X+16, anchor.Y+anchor.H+4, menuW, menuH, 12, a.currentWinBounds())
		ui.Overlay(func() {
			ui.Box().Key("bots-ctx-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(90)).
				Children(func() {
					components.MenuBackdrop("bots-ctx-backdrop", 90, dismiss)
					components.MenuCard(pal, "bots-ctx-card", x, y, menuW, 100).Children(func() {
						switch st.ctxMenuKind {
						case "bot":
							b := host.botByID(st.ctxMenuID)
							if b == nil {
								return
							}
							pauseLabel := a.t("bots.pauseTitle")
							pauseIcon := icons.pause
							if b.Paused {
								pauseLabel = a.t("bots.resume")
								pauseIcon = icons.resume
							}
							components.MenuItem(pal, "bot-ctx-avatar", icons.edit, a.t("bots.avatar.title"), "", nil).OnClick(func() {
								dismiss()
								a.openEditBotAvatarModal(b.ID)
							})
							components.MenuItem(pal, "bot-ctx-pause", pauseIcon, pauseLabel, "", nil).OnClick(func() {
								dismiss()
								host.togglePause(b.ID, nil)
							})
							components.MenuDivider(pal)
							components.MenuItem(pal, "bot-ctx-delete", icons.trash, a.t("bots.deleteBot"), "", nil).OnClick(func() {
								st.newMenuOpen = false
								st.ctxMenuKind = ""
								st.ctxMenuID = ""
								st.deleteKind = "bot"
								st.deleteID = b.ID
								st.deleteName = b.Name
								st.deleteSlug = b.Slug
								st.deleteOpen.Set(true)
								a.bumpBotHostRev(host)
							})
						case "chat":
							parts := strings.SplitN(st.ctxMenuID, "::", 2)
							if len(parts) != 2 {
								return
							}
							botID, chatID := parts[0], parts[1]
							b := host.botByID(botID)
							if b == nil {
								return
							}
							homeID := ""
							if len(b.Chats) > 0 {
								homeID = b.Chats[0].ID
							}
							isHome := homeID == chatID
							components.MenuItem(pal, "chat-ctx-reset", icons.refresh, a.t("bots.resetContext"), "", nil).OnClick(func() {
								dismiss()
								host.resetChatSession(botID, chatID, false, func() {
									if st.forceScroll == nil {
										st.forceScroll = map[string]bool{}
									}
									st.forceScroll["chat:"+botID+":"+chatID] = true
									a.showToast(a.t("bots.toastContextReset"))
								})
							})
							if !isHome {
								components.MenuDivider(pal)
								components.MenuItem(pal, "chat-ctx-delete", icons.trash, a.t("bots.deleteChat"), "", nil).OnClick(func() {
									dismiss()
									host.deleteChat(botID, chatID, func() {
										if st.unreadChats != nil {
											delete(st.unreadChats, botID+":"+chatID)
										}
										if st.activeBotID == botID && st.activeChat == chatID {
											st.viewKind = botViewChat
											st.activeBotID = botID
											st.activeChat = homeID
										}
										a.showToast(a.t("bots.toastChatDeleted"))
										a.bumpBotHostRev(host)
									})
								})
							}
						case "group":
							g := host.groupByID(st.ctxMenuID)
							if g == nil {
								return
							}
							components.MenuItem(pal, "grp-ctx-delete", icons.trash, a.t("bots.deleteGroup"), "", nil).OnClick(func() {
								st.newMenuOpen = false
								st.ctxMenuKind = ""
								st.ctxMenuID = ""
								st.deleteKind = "group"
								st.deleteID = g.ID
								st.deleteName = g.Name
								st.deleteSlug = ""
								st.deleteOpen.Set(true)
								a.bumpBotHostRev(host)
							})
						}
					})
				})
		})
	})
}

func (a *App) renderDeleteBotOrGroupModal(pal components.Palette, host botHost, st *botsUIState) {
	components.Modal(pal, st.deleteOpen, 420, "", func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			title := a.t("bots.confirmDeleteBotTitle")
			body := a.tf("bots.confirmDeleteBotBody", map[string]any{"name": st.deleteName, "slug": st.deleteSlug})
			cta := a.t("bots.deleteBot")
			if st.deleteKind == "group" {
				title = a.t("bots.confirmDeleteGroupTitle")
				body = a.tf("bots.confirmDeleteGroupBody", map[string]any{"name": st.deleteName})
				cta = a.t("bots.deleteGroup")
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(title).Style(
					s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
				)
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("confirm-del-bot-x").OnClick(func() {
					st.deleteOpen.Set(false)
				})
			})
			ui.Text(body).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("confirm-del-bot-cancel").OnClick(func() {
					st.deleteOpen.Set(false)
				})
				delBtn := ui.ButtonBase().Key("confirm-del-bot-go").Label(cta).Style(
					s.Padding(6, 14), s.Radius(components.RadiusControl), s.Background(pal.Danger), s.TextColor(pal.PrimaryText),
					s.Gap(6), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Hover(s.Opacity(0.9)), components.PressScale(0.97), components.HoverTransition,
				).OnClick(func() {
					kind := st.deleteKind
					id := st.deleteID
					name := st.deleteName
					st.deleteOpen.Set(false)
					switch kind {
					case "bot":
						if !host.isRemote() && st.runs != nil {
							st.runs.CancelPrefix(a.botRunKey(botViewChat, id+":"))
							if b := host.botByID(id); b != nil {
								for _, w := range b.Workers {
									st.runs.CancelRun(a.botRunKey(botViewWorker, w.ID))
								}
							}
							for _, g := range host.groups() {
								st.runs.CancelRun(a.botRunKey(botViewGroup, g.ID+":"+id))
							}
						}
						host.deleteBot(id, func() {
							if st.activeBotID == id {
								st.activeBotID = ""
								st.activeChat = ""
								st.activeWkID = ""
								st.soulDraftBot = ""
								st.heartbeatDraftBot = ""
								if rest := host.bots(); len(rest) > 0 {
									next := rest[0]
									if next.ID == id && len(rest) > 1 {
										next = rest[1]
									}
									if next.ID != id {
										st.viewKind = botViewChat
										st.activeBotID = next.ID
										if len(next.Chats) > 0 {
											st.activeChat = next.Chats[0].ID
										}
										st.soulDraftBot = next.ID
										if st.soulDraft != nil {
											st.soulDraft.Set(next.Soul)
										}
										st.heartbeatDraftBot = next.ID
										if st.heartbeatDraft != nil {
											st.heartbeatDraft.Set(next.Heartbeat)
										}
									}
								} else if grps := host.groups(); len(grps) > 0 {
									st.viewKind = botViewGroup
									st.activeGrpID = grps[0].ID
								}
							}
							a.bumpBotHostRev(host)
							a.showToast(a.tf("bots.toastBotDeleted", map[string]any{"name": name}))
						})
					case "group":
						if !host.isRemote() && st.runs != nil {
							st.runs.CancelPrefix(a.botRunKey(botViewGroup, id+":"))
						}
						host.deleteGroup(id, func() {
							if st.viewKind == botViewGroup && st.activeGrpID == id {
								st.activeGrpID = ""
								if rest := host.bots(); len(rest) > 0 {
									next := rest[0]
									st.viewKind = botViewChat
									st.activeBotID = next.ID
									if len(next.Chats) > 0 {
										st.activeChat = next.Chats[0].ID
									}
								} else if grps := host.groups(); len(grps) > 0 {
									for _, g := range grps {
										if g.ID != id {
											st.activeGrpID = g.ID
											break
										}
									}
								}
							}
							a.bumpBotHostRev(host)
							a.showToast(a.tf("bots.toastGroupDeleted", map[string]any{"name": name}))
						})
					}
				})
				delBtn.Children(func() {
					ui.Icon(icons.trash).Style(s.FontSize(13), s.TextColor(pal.PrimaryText))
					ui.Text(cta).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
				})
			})
		})
	})
}

func localHostLabel(a *App) string {
	switch runtime.GOOS {
	case "darwin":
		return a.t("bots.hostLocalMac")
	case "windows":
		return a.t("bots.hostLocalWin")
	default:
		return a.t("bots.hostLocalLinux")
	}
}

// renderCreateBotModal mirrors Orca's clean New Bot dialog:
// Avatar (with edit badge) + large inline name input, generous role textarea,
// two-column Host & Agent selectors, dashed "+ Link to project" pill, and
// footer with "Templates" switcher + monochrome "Create ⌘↵" CTA.
func (a *App) renderCreateBotModal(pal components.Palette, host botHost, st *botsUIState) {
	components.Modal(pal, st.createOpen, 500, "", func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)

			curHost := localHostLabel(a)
			var selectedRemoteHost *remote.Host
			if st.createHostURL != "" {
				for i := range a.hosts.saved {
					if a.hosts.saved[i].URL == st.createHostURL {
						h := a.hosts.saved[i]
						selectedRemoteHost = &h
						if strings.TrimSpace(h.Name) != "" {
							curHost = h.Name
						} else {
							curHost = h.URL
						}
						break
					}
				}
				if selectedRemoteHost == nil {
					st.resetCreateHost("")
				}
			}
			isTargetRemote := st.createHostURL != ""
			targetHost := a.existingBotHostForURL(st.createHostURL)
			_, hasTemplates := targetHost.(botTemplatesHost)

			a.ensureCreateBotAgentDefaults(st)
			curAgentLabel := a.createBotAgentModelDisplay(st)
			var permOpts []agent.PermissionOption
			if targetHost != nil {
				permOpts = targetHost.permissionOptions("", "", agent.Provider(st.createProv))
			}
			permChoices, _ := a.botPermChoices(agent.Provider(st.createProv), "", permOpts)
			permIdx := st.createPermIdx
			if permIdx < 0 || permIdx >= len(permChoices) {
				permIdx = 0
			}
			curPermLabel := ""
			curPermCanonical := ""
			if len(permChoices) > 0 {
				curPermLabel = permChoices[permIdx].label
				curPermCanonical = permChoices[permIdx].canonical
			}

			projects := a.createBotProjects(st)
			submitCreate := func() {
				prov := string(st.createProv)
				if isTargetRemote {
					if st.createRemoteAgentsLoading {
						a.showToast(a.t("hosts.connecting"))
						return
					}
					if strings.TrimSpace(prov) == "" {
						if st.createRemoteAgentsErr != "" {
							a.showToast(st.createRemoteAgentsErr)
						} else {
							a.showToast(a.t("hosts.noAgent"))
						}
						return
					}
				} else if strings.TrimSpace(prov) == "" {
					prov = "claude"
				}
				var allowedRepos []string
				for _, r := range projects {
					if st.createLinkedRepos[r.Name] {
						allowedRepos = append(allowedRepos, r.Name)
					}
				}
				perm := curPermCanonical
				if strings.TrimSpace(perm) == "" {
					perm = a.BotsDefaultPermission
				}
				if strings.TrimSpace(perm) == "" {
					perm = botPermissionModes[0]
				}
				botName := strings.TrimSpace(st.createName.Peek())
				if botName == "" && st.createTplID != "" {
					for _, rawTpl := range bots.BuiltInTemplates() {
						if rawTpl.ID == st.createTplID {
							botName = a.localizedBotTemplate(rawTpl).Name
							break
						}
					}
				}
				if botName == "" {
					botName = a.t("bots.defaultBotName")
				}
				avatarSpec := st.createAvatar
				if isTargetRemote && strings.HasPrefix(avatarSpec, "file:") {
					avatarSpec = "penguin"
				}
				createIn := bots.CreateBotInput{
					Name:           botName,
					Avatar:         avatarSpec,
					Host:           curHost,
					TemplateID:     st.createTplID,
					Purpose:        strings.TrimSpace(st.createPurpose.Peek()),
					WelcomeText:    a.tf("bots.welcomeMessage", map[string]any{"name": botName}),
					Provider:       prov,
					Model:          st.createModel,
					Effort:         st.createEffort,
					ServiceTier:    st.createServiceTier,
					PermissionMode: perm,
					AllowedRepos:   allowedRepos,
					OwnerName:      "Owner",
				}
				targetURL := st.createHostURL
				resolvedTarget := a.botHostForURL(targetURL)
				if resolvedTarget == nil {
					a.showToast(a.t("hosts.connecting"))
					return
				}
				if a.ModelPicker.Open && a.ModelPicker.ForBots {
					a.closeModelPicker()
				}
				st.createAvatarPick = false
				st.createHostPick = false
				st.createRepoPick = false
				st.createOpen.Set(false)
				resolvedTarget.createBot(createIn, func(created *bots.Bot) {
					if resolvedTarget.isRemote() {
						if r := a.remoteSession(targetURL); r != nil {
							a.switchHost(r.host)
							a.setActivePage("bots")
							if created != nil {
								targetST := r.ensureBotsHost().uiState()
								if targetST != nil {
									targetST.activeBotID = created.ID
									if len(created.Chats) > 0 {
										targetST.activeChat = created.Chats[0].ID
									} else {
										targetST.activeChat = ""
									}
									targetST.viewKind = botViewChat
								}
								if r.bots != nil {
									r.bots.activeBotID = created.ID
									if len(created.Chats) > 0 {
										r.bots.activeChat = created.Chats[0].ID
									}
									r.bots.viewKind = botViewChat
									r.refreshBots()
								}
							}
							resolvedTarget.refresh()
						}
						a.showToast(a.tf("bots.toastCreated", map[string]any{"name": botName}))
						return
					}
					if created == nil {
						return
					}
					if imgHost, ok := resolvedTarget.(botAvatarImageHost); ok && strings.HasPrefix(avatarSpec, "file:") {
						src := strings.TrimSpace(strings.TrimPrefix(avatarSpec, "file:"))
						_, _ = imgHost.setBotAvatarFile(created.ID, src)
					}
					if a.remoteWorkspace() != nil {
						a.switchHost(remote.Host{})
					}
					firstChat := ""
					if len(created.Chats) > 0 {
						firstChat = created.Chats[0].ID
					}
					a.openBotChat(created.ID, firstChat)
					a.showToast(a.tf("bots.toastCreated", map[string]any{"name": created.Name}))
				})
			}

			// Header row: title + close X
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(a.t("bots.modal.createTitle")).Style(
					s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
				)
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("create-bot-x").OnClick(func() {
					st.createAvatarPick = false
					st.createHostPick = false
					st.createRepoPick = false
					st.createOpen.Set(false)
				})
			})

			components.ModalFields(func() {
				// Hero row: 64x64 Mascot Avatar + floating edit badge + large borderless Name input
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16), s.Padding(4, 0, 2, 0)).Children(func() {
					var avatarWrap ui.Element
					toggleAvatar := func() {
						st.createAvatarPick = !st.createAvatarPick
						if st.createAvatarPick {
							st.createAvatarAnchor = avatarWrap.Bounds()
							st.createHostPick = false
							st.createRepoPick = false
							a.syncAvatarStudioFromSpec(st.createAvatar)
						}
						a.bumpBotHostRev(host)
					}
					avatarWrap = ui.Box().Style(s.Width(68), s.Height(68), s.NoShrink(true)).Children(func() {
						ui.ButtonBase().Key("create-bot-avatar-btn").Label(a.t("bots.modal.changeAvatar")).Style(
							s.Width(64), s.Height(64), s.Cursor(s.CursorPointer), components.PressScale(0.96),
						).OnClick(toggleAvatar).Children(func() {
							a.renderBotAvatar(pal, st.createAvatar, 64, nil)
						})
						// Floating circular edit pencil badge at bottom-right
						ui.ButtonBase().Key("create-bot-avatar-edit").Label(a.t("bots.modal.changeAvatar")).Style(
							s.Position(s.Absolute), s.Right(0), s.Bottom(0),
							s.Width(24), s.Height(24), s.Radius(components.RadiusPill),
							s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border),
							s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
							s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: pal.ShadowSoft}),
						).OnClick(toggleAvatar).Children(func() {
							ui.Icon(icons.edit).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						})
					})

					ui.TextInputBase(st.createName).
						Placeholder(a.t("bots.modal.namePlaceholder")).
						OnSubmit(submitCreate).
						Key("create-bot-name").
						Style(
							s.Grow(1), s.MinWidth(0), s.FontSize(20), s.FontWeight(components.WeightMedium),
							s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted),
							s.Padding(6, 2),
						)
				})

				a.renderBotPrompt(pal, "create-bot-purpose", st.createPurpose, "bots.modal.purposeLabel", "bots.modal.purposePlaceholder")

				// Two-column Host & Agent dropdown row
				ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
						ui.Text(a.t("bots.modal.hostLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						var hostBtn ui.Element
						hostBtn = ui.ButtonBase().Key("create-bot-host").Label(curHost).Style(
							s.Width(s.Fill), s.Height(36), s.Padding(0, 11), s.Radius(10),
							s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Cursor(s.CursorPointer),
							s.Hover(s.BorderColor(pal.BorderStrong)), components.HoverTransition,
						).OnClick(func() {
							st.createHostPick = !st.createHostPick
							if st.createHostPick {
								st.createHostAnchor = hostBtn.Bounds()
								st.createAvatarPick = false
								st.createRepoPick = false
							}
							a.bumpBotHostRev(host)
						})
						hostIcon := icons.terminal
						if isTargetRemote {
							hostIcon = icons.globe
						}
						hostBtn.Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
								ui.Icon(hostIcon).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
								ui.Text(curHost).Style(s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true))
							})
							ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
						})
					})

					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
						ui.Text(a.t("bots.modal.agentLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						var provBtn ui.Element
						provBtn = ui.ButtonBase().Key("create-bot-prov").Label(curAgentLabel).Style(
							s.Width(s.Fill), s.Height(36), s.Padding(0, 11), s.Radius(10),
							s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Cursor(s.CursorPointer),
							s.Hover(s.BorderColor(pal.BorderStrong)), components.HoverTransition,
						).OnClick(func() {
							a.openBotModelPicker("create", "", st.createProv, provBtn.Bounds())
						})
						provBtn.Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0), s.Grow(1)).Children(func() {
								textColor := pal.Text
								if isTargetRemote && st.createRemoteAgentsLoading {
									ui.Spinner().Style(s.FontSize(13), s.TextColor(pal.TextMuted))
									textColor = pal.TextMuted
								} else if st.createProv == "" {
									ui.Icon(icons.bot).Style(s.FontSize(13), s.TextColor(pal.TextMuted), s.NoShrink(true))
									textColor = pal.TextMuted
								} else {
									renderProviderIcon(st.createProv, 15, pal)
								}
								ui.Text(curAgentLabel).Style(s.FontSize(12), s.TextColor(textColor), s.SingleLine(true), s.MinWidth(0))
							})
							ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
						})
					})
				})

				// Permission mode selector (available on both local and remote hosts)
				if len(permChoices) > 0 {
					ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
						ui.Text(a.t("bots.permissionMode")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						var permBtn ui.Element
						permBtn = ui.ButtonBase().Key("create-bot-perm").Label(curPermLabel).Style(
							s.Width(s.Fill), s.Height(36), s.Padding(0, 11), s.Radius(10),
							s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Cursor(s.CursorPointer),
							s.Hover(s.BorderColor(pal.BorderStrong)), components.HoverTransition,
						).OnClick(func() {
							a.openBotPermPicker("__create__", false, permBtn.Bounds())
						})
						permBtn.Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
								ui.Icon(icons.shield).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
								ui.Text(curPermLabel).Style(s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true))
							})
							ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
						})
					})
				}

				// "+ Link to project" pill + linked repo chips (opens floating popover anchored to this button)
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
					for _, repo := range projects {
						rName := repo.Name
						if !st.createLinkedRepos[rName] {
							continue
						}
						components.RemovableChip(pal, "unlink-repo-"+rName, botProjectLabel(rName), icons.closeX).Tooltip(rName).OnClick(func() {
							delete(st.createLinkedRepos, rName)
							a.bumpBotHostRev(host)
						})
					}
					var linkBtn ui.Element
					linkBtn = ui.ButtonBase().Key("create-bot-link-project").Label(a.t("bots.modal.linkProject")).Style(
						s.Padding(5, 11), s.Radius(components.RadiusPill),
						s.BorderWidth(1),
						s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer),
						components.HoverTransition,
					).OnClick(func() {
						st.createRepoPick = !st.createRepoPick
						if st.createRepoPick {
							st.createRepoAnchor = linkBtn.Bounds()
							if selectedRemoteHost != nil && st.createRemoteRepos == nil {
								if st.createRemoteAgentsLoading {
									st.createRepoToastOnErr = true
								} else {
									a.loadCreateBotRemoteMetadata(st, *selectedRemoteHost, true)
								}
							}
						}
						a.bumpBotHostRev(host)
					})
					if st.createRepoPick {
						linkBtn.Style(s.Background(pal.SurfaceActive), s.BorderColor(pal.BorderStrong))
					} else {
						linkBtn.Style(s.Background(pal.Background), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)))
					}
					linkBtn.Children(func() {
						ui.Icon(icons.plus).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
						ui.Text(a.t("bots.modal.linkProject")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					})
				})
			})

			// Footer: Templates switcher (local only) + Create [⌘↵]
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End), s.Gap(10), s.Padding(8, 0, 0, 0)).Children(func() {
				if hasTemplates {
					components.GhostButton(pal, a.t("bots.modal.templatesBtn"), icons.sparkles, pal.Text, false).Key("create-bot-open-tpls").OnClick(func() {
						a.openBotTemplatesModal()
					})
				}
				components.PrimaryKeycapButton(pal, a.t("bots.modal.createBtn"), "⌘↵", a.t("bots.modal.createBtn")).Key("create-bot-confirm").OnClick(submitCreate)
			})
		})
	})
}

// pickBotRepoFolder opens the native OS directory picker, registers the chosen
// repository/folder in Cove without hijacking the current Bots modal, and calls
// onLinked with the unambiguous repository reference on the UI thread.
func (a *App) pickBotRepoFolder(onLinked func(repoName string)) {
	if a.Win == nil {
		return
	}
	title := a.t("sidebar.addRepoTitle")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.Win,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		info, err := git.InspectWorkspace(context.Background(), paths[0])
		a.runOnUI(func() {
			if err != nil {
				a.pendingToast = addLocalRepoErrorToast(a.currentLocaleTag(), err)
				a.markBots()
				return
			}
			repo := a.registerRealRepo(info)
			a.savePreferences()
			if a.Win != nil && !repo.NonGit {
				a.syncRealRepoAsync(repo)
			}
			a.Sync()
			if onLinked != nil {
				for _, project := range a.localBotProjects(nil) {
					if project.Path == repo.Path {
						onLinked(project.Name)
						break
					}
				}
			}
		})
	}()
}

func (a *App) renderCreateBotAvatarPopover(pal components.Palette, host botHost, st *botsUIState) {
	ui.Dynamic(func() {
		watchBotHostRev(host)
		if !st.createOpen.Get() || !st.createAvatarPick {
			return
		}
		targetHost := a.existingBotHostForURL(st.createHostURL)
		var onPickImg func()
		if _, ok := targetHost.(botAvatarImageHost); ok {
			onPickImg = func() {
				a.pickBotAvatarImage(func(path string) {
					st.createAvatar = "file:" + path
					a.bumpBotHostRev(host)
				})
			}
		}
		dismiss := func() {
			st.createAvatarPick = false
			a.bumpBotHostRev(host)
		}
		const (
			cardW float32 = 360
			estH  float32 = 270
			gap   float32 = 6
			pad   float32 = 12
		)
		winBounds := a.currentWinBounds()
		anchor := st.createAvatarAnchor
		rawX := anchor.X
		rawY := anchor.Y + anchor.H + gap
		if anchor.W <= 0 {
			rawX = (winBounds.W - cardW) / 2
			rawY = winBounds.H / 3
		} else {
			if winBounds.W > 0 && rawX+cardW+pad > winBounds.W {
				rawX = anchor.X + anchor.W - cardW
			}
			if winBounds.H > 0 && rawY+estH+pad > winBounds.H && anchor.Y >= estH+gap+pad {
				rawY = anchor.Y - gap - estH
			}
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)

		ui.Overlay(func() {
			layer := ui.Box().Key("create-bot-avatar-pop-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(120))
			layer.Children(func() {
				components.MenuBackdrop("create-bot-avatar-pop-backdrop", 120, dismiss).Label("Dismiss avatar picker")
				card := components.MenuCard(pal, "create-bot-avatar-picker", px, py, cardW, 121)
				card.Style(s.Padding(8), s.Gap(6)).Children(func() {
					a.renderBotAvatarStudio(pal, st, "create", st.createAvatar, func(next string) {
						st.createAvatar = next
						a.bumpBotHostRev(host)
					}, onPickImg)
				})
			})
		})
	})
}

func (a *App) renderCreateBotHostPopover(pal components.Palette, host botHost, st *botsUIState) {
	ui.Dynamic(func() {
		watchBotHostRev(host)
		if !st.createOpen.Get() || !st.createHostPick {
			return
		}
		dismiss := func() {
			st.createHostPick = false
			a.bumpBotHostRev(host)
		}
		const (
			cardW float32 = 260
			gap   float32 = 6
			pad   float32 = 12
		)
		estH := float32((len(a.hosts.saved)+1)*40 + 54)
		winBounds := a.currentWinBounds()
		anchor := st.createHostAnchor
		rawX := anchor.X
		rawY := anchor.Y + anchor.H + gap
		if anchor.W <= 0 {
			rawX = (winBounds.W - cardW) / 2
			rawY = winBounds.H / 2
		} else {
			if winBounds.W > 0 && rawX+cardW+pad > winBounds.W {
				rawX = anchor.X + anchor.W - cardW
			}
			if winBounds.H > 0 && rawY+estH+pad > winBounds.H && anchor.Y >= estH+gap+pad {
				rawY = anchor.Y - gap - estH
			}
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)
		localLbl := localHostLabel(a)

		ui.Overlay(func() {
			layer := ui.Box().Key("create-bot-host-pop-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(120))
			layer.Children(func() {
				components.MenuBackdrop("create-bot-host-pop-backdrop", 120, dismiss).Label("Dismiss host picker")
				card := components.MenuCard(pal, "create-bot-host-picker", px, py, cardW, 121)
				card.Style(s.Padding(6), s.Gap(3)).Children(func() {
					renderRow := func(key, label, subtitle string, icon *ui.SVG, selected bool, onPick func()) {
						row := ui.ButtonBase().Key(key).Label(label).Style(
							s.Width(s.Fill), s.Padding(7, 9), s.Radius(8),
							s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
							s.Cursor(s.CursorPointer), components.HoverTransition,
						).OnClick(onPick)
						if selected {
							row.Style(s.Background(pal.SurfaceActive))
						} else {
							row.Style(s.Background(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
						}
						row.Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
								ui.Icon(icon).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
								ui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(1)).Children(func() {
									ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
									if subtitle != "" {
										ui.Text(subtitle).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
									}
								})
							})
							if selected {
								ui.Icon(icons.check).Style(s.FontSize(13), s.TextColor(pal.Success), s.NoShrink(true))
							}
						})
					}
					renderRow("create-bot-host-local", localLbl, "", icons.terminal, st.createHostURL == "", func() {
						a.selectCreateBotHost(st, nil)
					})
					for idx, hItem := range a.hosts.saved {
						h := hItem
						lbl := h.Name
						if strings.TrimSpace(lbl) == "" {
							lbl = h.URL
						}
						renderRow(fmt.Sprintf("create-bot-host-remote-%d", idx), lbl, h.URL, icons.globe, st.createHostURL == h.URL, func() {
							a.selectCreateBotHost(st, &h)
						})
					}
					components.Divider(pal)
					ui.ButtonBase().Key("create-bot-host-manage").Label(a.t("hosts.title")).Style(
						s.Width(s.Fill), s.Padding(6, 9), s.Radius(8),
						s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer),
						s.Background(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
					).OnClick(func() {
						st.createHostPick = false
						st.createOpen.Set(false)
						a.SettingsSection = settingsSecRemote
						a.OpenSettings()
					}).Children(func() {
						ui.Icon(icons.settings).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
						ui.Text(a.t("hosts.title")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					})
				})
			})
		})
	})
}

func (a *App) renderCreateBotRepoPopover(pal components.Palette, host botHost, st *botsUIState) {
	ui.Dynamic(func() {
		watchBotHostRev(host)
		if !st.createOpen.Get() || !st.createRepoPick {
			return
		}
		isTargetRemote := st.createHostURL != ""
		dismiss := func() {
			st.createRepoPick = false
			a.bumpBotHostRev(host)
		}
		const (
			cardW float32 = 300
			gap   float32 = 6
			pad   float32 = 12
		)
		projects := a.createBotProjects(st)
		estRows := len(projects)
		if estRows == 0 {
			estRows = 1
		}
		if estRows > 4 {
			estRows = 4
		}
		estH := float32(estRows*44 + 54)
		if len(projects) > 4 {
			estH += 38
		}
		winBounds := a.currentWinBounds()
		anchor := st.createRepoAnchor
		rawX := anchor.X
		rawY := anchor.Y + anchor.H + gap
		if anchor.W <= 0 {
			rawX = (winBounds.W - cardW) / 2
			rawY = winBounds.H / 2
		} else {
			if winBounds.W > 0 && rawX+cardW+pad > winBounds.W {
				rawX = anchor.X + anchor.W - cardW
			}
			if winBounds.H > 0 && rawY+estH+pad > winBounds.H && anchor.Y >= estH+gap+pad {
				rawY = anchor.Y - gap - estH
			}
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)

		ui.Overlay(func() {
			layer := ui.Box().Key("create-bot-repo-pop-layer").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismiss).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(120))
			layer.Children(func() {
				components.MenuBackdrop("create-bot-repo-pop-backdrop", 120, dismiss).Label("Dismiss project picker")
				card := components.MenuCard(pal, "create-bot-repo-picker", px, py, cardW, 121)
				card.Style(s.Padding(8), s.Gap(6)).Children(func() {
					if st.createHostURL != "" && st.createRemoteRepos == nil {
						ui.Text(a.t("hosts.connecting")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						return
					}
					q := ""
					if st.createRepoQuery != nil {
						if len(projects) > 4 {
							components.SearchInput(pal, st.createRepoQuery, a.t("bots.modal.searchProjects"), icons.search).Key("create-bot-repo-search")
						}
						q = strings.ToLower(strings.TrimSpace(st.createRepoQuery.Get()))
					}
					var matched []Repo
					for _, repo := range projects {
						if q != "" &&
							!strings.Contains(strings.ToLower(repo.Name), q) &&
							!strings.Contains(strings.ToLower(repo.Path), q) {
							continue
						}
						matched = append(matched, repo)
					}
					if len(matched) == 0 {
						ui.Box().Style(s.Width(s.Fill), s.Padding(8, 6)).Children(func() {
							ui.Text(a.t("bots.modal.noReposToLink")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
					} else {
						ui.ScrollView().Key("create-bot-repo-list").Style(s.Width(s.Fill), s.MaxHeight(196)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
								for _, repoItem := range matched {
									repo := repoItem
									rName := repo.Name
									selected := st.createLinkedRepos[rName]
									row := ui.ButtonBase().Key("create-bot-repo-opt-"+rName).Label("@"+rName).Tooltip(rName).Style(
										s.Width(s.Fill), s.Padding(6, 8), s.Radius(8),
										s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
										s.Cursor(s.CursorPointer), components.HoverTransition,
									).OnClick(func() {
										if st.createLinkedRepos[rName] {
											delete(st.createLinkedRepos, rName)
										} else {
											st.createLinkedRepos[rName] = true
										}
										a.bumpBotHostRev(host)
									})
									if selected {
										row.Style(s.Background(pal.SurfaceActive))
									} else {
										row.Style(s.Background(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
									}
									row.Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
											ui.Icon(icons.folder).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
											ui.Column().Style(s.MinWidth(0), s.Grow(1), s.Gap(1)).Children(func() {
												ui.Text(botProjectLabel(rName)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
												if strings.TrimSpace(repo.Path) != "" {
													ui.Text(repo.Path).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
												}
											})
										})
										if selected {
											ui.Icon(icons.check).Style(s.FontSize(13), s.TextColor(pal.Success), s.NoShrink(true))
										}
									})
								}
							})
						})
					}
					if isTargetRemote {
						return
					}
					components.Divider(pal)
					ui.ButtonBase().Key("create-bot-browse-repo").Label(a.t("bots.modal.browseFolder")).Style(
						s.Width(s.Fill), s.Padding(6, 8), s.Radius(8),
						s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer),
						s.Background(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
					).OnClick(func() {
						generation := st.createRepoRev
						a.pickBotRepoFolder(func(repoName string) {
							if generation != st.createRepoRev || !st.createOpen.Peek() {
								return
							}
							st.createLinkedRepos[repoName] = true
							a.bumpBotHostRev(host)
						})
					}).Children(func() {
						ui.Icon(icons.plus).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
						ui.Text(a.t("bots.modal.browseFolder")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					})
				})
			})
		})
	})
}

// renderBotTemplatesModal mirrors Orca's two-pane Bot Templates browser:
// Left: search + category filter pills + grouped scrollable template list.
// Right: rich detail preview (avatar, tagline, Use Template CTA, sample chat card,
// "What it does first", and "What's included" skill/trigger/connector breakdown).
func (a *App) renderBotTemplatesModal(pal components.Palette, host botHost, st *botsUIState) {
	if _, ok := host.(botTemplatesHost); !ok {
		return
	}
	components.Modal(pal, st.templatesOpen, 920, "", func() {
		if st.tplListScroll == nil {
			st.tplListScroll = ui.NewScrollState()
		}
		if st.tplDetailScroll == nil {
			st.tplDetailScroll = ui.NewScrollState()
		}
		listScroll := st.tplListScroll
		detailScroll := st.tplDetailScroll

		rawTpls := bots.BuiltInTemplates()
		allTpls := make([]bots.BotTemplate, 0, len(rawTpls))
		for _, rt := range rawTpls {
			allTpls = append(allTpls, a.localizedBotTemplate(rt))
		}

		type catDef struct {
			id       string
			labelKey string
		}
		cats := []catDef{
			{"", "bots.tpl.catAll"},
			{"personal", "bots.tpl.catPersonal"},
			{"writing", "bots.tpl.catWriting"},
			{"learning", "bots.tpl.catLearning"},
			{"life", "bots.tpl.catLife"},
			{"planning", "bots.tpl.catPlanning"},
			{"support", "bots.tpl.catSupport"},
			{"coding", "bots.tpl.catCoding"},
			{"release", "bots.tpl.catRelease"},
			{"ops", "bots.tpl.catOps"},
		}
		catLabel := func(catID string) string {
			for _, c := range cats {
				if c.id == catID {
					return a.t(c.labelKey)
				}
			}
			return catID
		}

		filterAndSelect := func() (string, []bots.BotTemplate, bots.BotTemplate, bool) {
			q := strings.ToLower(strings.TrimSpace(st.tplSearch.Get()))
			var filtered []bots.BotTemplate
			for _, t := range allTpls {
				if st.tplCategory != "" && t.Category != st.tplCategory {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Desc+" "+t.SkillTitle+" "+t.Category+" "+catLabel(t.Category)), q) {
					continue
				}
				filtered = append(filtered, t)
			}

			var selected bots.BotTemplate
			foundSel := false
			for _, t := range filtered {
				if t.ID == st.tplSelectedID {
					selected = t
					foundSel = true
					break
				}
			}
			if !foundSel && len(filtered) > 0 {
				selected = filtered[0]
				st.tplSelectedID = selected.ID
				foundSel = true
			}
			return q, filtered, selected, foundSel
		}

		// Top Header Bar
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(0, 0, 12, 0), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.NoShrink(true),
		).Children(func() {
			ui.Text(a.t("bots.tpl.title")).Style(
				s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
			)
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				components.GhostButton(pal, a.t("bots.tpl.fromLink"), icons.external, pal.TextSecondary, false).Key("tpl-hdr-import").OnClick(func() {
					a.openImportBotModal()
				})
				components.SecondaryButton(pal, a.t("bots.tpl.blankBot"), icons.plus).Key("tpl-hdr-blank").OnClick(func() {
					a.openCreateBotModal()
				})
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("tpl-hdr-close").OnClick(func() {
					st.templatesOpen.Set(false)
				})
			})
		})

		// Keep SearchInput and both ScrollViews outside ui.Dynamic so clicking a
		// template row or receiving background botsRev ticks never remounts the
		// scroll containers and resets the list back to the top.
		hasFilterKey := false
		lastFilterKey := ""
		hasDetailID := false
		lastDetailID := ""

		// Two-Pane Body (Left ~56% catalog, Right ~44% live detail preview)
		ui.Row().Style(s.Width(s.Fill), s.Height(520), s.Gap(0)).Children(func() {
			// LEFT PANE: Search + Category pills + Grouped template list
			ui.Column().Style(s.Grow(56), s.MinWidth(0), s.Height(s.Fill), s.Padding(12, 16, 0, 0), s.Gap(10)).Children(func() {
				components.SearchInput(pal, st.tplSearch, a.t("bots.tpl.searchPlaceholder"), icons.search).Key("tpl-search-input")

				// Category filter pills
				ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Children(func() {
					ui.Dynamic(func() {
						watchBotHostRev(host)
						for _, c := range cats {
							cat := c
							active := st.tplCategory == cat.id
							pill := ui.ButtonBase().Key("tpl-cat-"+cat.id).Label(a.t(cat.labelKey)).Style(
								s.Padding(4, 10), s.Radius(8), s.BorderWidth(1), s.Cursor(s.CursorPointer),
								components.HoverTransition,
							).OnClick(func() {
								if st.tplCategory == cat.id {
									return
								}
								st.tplCategory = cat.id
								listScroll.ScrollTo(0, 0)
								detailScroll.ScrollTo(0, 0)
								a.bumpBotHostRev(host)
							})
							if active {
								pill.Style(s.Background(pal.SurfaceActive), s.BorderColor(pal.BorderStrong))
							} else {
								pill.Style(s.Background(pal.Surface), s.BorderColor(pal.BorderSubtle), s.Hover(s.Background(pal.SurfaceHover)))
							}
							pill.Children(func() {
								fg := pal.TextSecondary
								w := components.WeightRegular
								if active {
									fg = pal.Text
									w = components.WeightMedium
								}
								ui.Text(a.t(cat.labelKey)).Style(s.FontSize(11), s.FontWeight(w), s.TextColor(fg), s.SingleLine(true))
							})
						}
					})
				})

				// Grouped scrollable template rows
				ui.ScrollView().Key("tpl-list-scroll").TrackScroll(listScroll).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Dynamic(func() {
						watchBotHostRev(host)
						q, filtered, selected, foundSel := filterAndSelect()
						filterKey := st.tplCategory + "\x00" + q
						if hasFilterKey && filterKey != lastFilterKey {
							listScroll.ScrollTo(0, 0)
						}
						lastFilterKey = filterKey
						hasFilterKey = true

						ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 4, 12, 0)).Children(func() {
							lastCat := ""
							for _, item := range filtered {
								tpl := item
								if tpl.Category != lastCat {
									lastCat = tpl.Category
									ui.Text(catLabel(tpl.Category)).Style(
										s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted),
										s.Padding(8, 6, 4, 6),
									)
								}
								isSel := foundSel && selected.ID == tpl.ID
								row := ui.ButtonBase().Key("tpl-row-"+tpl.ID).Label(tpl.Name).Style(
									s.Width(s.Fill), s.Padding(8, 10), s.Radius(12), s.Align(s.Center), s.Gap(10),
									s.Cursor(s.CursorPointer), components.HoverTransition,
								).OnClick(func() {
									if st.tplSelectedID == tpl.ID {
										return
									}
									st.tplSelectedID = tpl.ID
									a.bumpBotHostRev(host)
								})
								if isSel {
									row.Style(s.Background(pal.SurfaceMuted))
								} else {
									row.Style(s.Hover(s.Background(pal.SurfaceHover)))
								}
								row.Children(func() {
									a.renderBotAvatar(pal, tpl.Avatar, 36, nil)
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Text(tpl.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
											if tpl.NeedsSetup {
												components.Badge(pal.SurfaceMuted, pal.TextMuted, a.t("bots.tpl.needsSetup"))
											}
										})
										ui.Text(tpl.Desc).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
									})
									if isSel {
										components.SecondaryButton(pal, a.t("bots.tpl.useShort"), nil).Key("tpl-row-use-" + tpl.ID).OnClick(func() {
											a.openCreateBotFromTemplate(tpl)
										})
									}
								})
							}
						})
					})
				})
			})

			// RIGHT PANE: Detail Preview
			ui.ScrollView().Key("tpl-detail-scroll").TrackScroll(detailScroll).Style(
				s.Grow(44), s.MinWidth(0), s.Height(s.Fill),
				s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.BorderSubtle),
				s.Padding(14, 4, 14, 18),
			).Children(func() {
				ui.Dynamic(func() {
					watchBotHostRev(host)
					_, _, selected, foundSel := filterAndSelect()
					if !foundSel {
						return
					}
					if hasDetailID && selected.ID != lastDetailID {
						detailScroll.ScrollTo(0, 0)
					}
					lastDetailID = selected.ID
					hasDetailID = true

					ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
						// Avatar + Title + Category/Provider
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
							a.renderBotAvatar(pal, selected.Avatar, 50, nil)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
								ui.Text(selected.Name).Style(s.FontSize(16), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
								ui.Text(a.tf("bots.tpl.providedBy", map[string]any{"category": catLabel(selected.Category)})).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							})
						})

						ui.Text(selected.Desc).Style(s.FontSize(13), s.TextColor(pal.Text))

						// Full-width "Use template..." primary button
						components.PrimaryButton(pal, a.t("bots.tpl.useTemplate"), nil).Key("tpl-use-cta").Style(
							s.Width(s.Fill), s.Justify(s.Center), s.Padding(8, 14),
						).OnClick(func() {
							a.openCreateBotFromTemplate(selected)
						})

						// Example message preview card
						if selected.SampleOutput != "" {
							components.Card(pal).Style(s.Padding(11, 13), s.Radius(12)).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										a.renderBotAvatar(pal, selected.Avatar, 16, nil)
										ui.Text(selected.Name).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
										ui.Text(a.t("bots.tpl.inItsSession")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
									})
									ui.Text(selected.SampleOutput).Style(s.FontSize(12), s.TextColor(pal.Text))
								})
							})
						}

						// "What it does first"
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.Text(a.t("bots.tpl.firstSteps")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
							ui.Text(selected.FirstSteps).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
						})

						// "What's included" (Skill + Trigger + Connector)
						ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
							ui.Text(a.t("bots.tpl.included")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
							if selected.SkillTitle != "" {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
									ui.Icon(icons.fileCode).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Text(selected.SkillTitle).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
										ui.Text(selected.SkillDesc).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
									})
								})
							}
							if selected.TriggerTitle != "" {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
									ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Start), s.Gap(8)).Children(func() {
										ui.Icon(icons.sparkles).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
											ui.Text(selected.TriggerTitle).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
											ui.Text(selected.TriggerDesc).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
										})
									})
									ui.Text(selected.TriggerMode).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
								})
							}
							if selected.ConnectorKind != "" {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
										ui.Icon(icons.globe).Style(s.FontSize(13), s.TextColor(pal.TextSecondary), s.NoShrink(true))
										ui.Text(a.botConnectorName(selected.ConnectorKind)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
									})
									ui.Text(a.t("bots.tpl.notConnected")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
								})
							}
						})
					})
				})
			})
		})
	})
}

func (a *App) renderAddConnectorModal(pal components.Palette, host botHost, st *botsUIState) {
	components.Modal(pal, st.connectorOpen, 820, "", func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			q := strings.ToLower(strings.TrimSpace(st.connectorSearch.Get()))
			b := activeBotForHost(host, st)
			if b == nil {
				return
			}
			advHost, hasAdv := host.(botAdvancedConnectorsHost)

			enabledMap := map[bots.ConnectorKind]bots.ConnectorConfig{}
			existingByKind := map[bots.ConnectorKind]bots.ConnectorConfig{}
			existingByKey := map[string]bots.ConnectorConfig{}
			var customMCPs []bots.ConnectorConfig
			for _, ec := range b.Connectors {
				existingByKind[ec.Kind] = ec
				existingByKey[ec.Key()] = ec
				if ec.Kind == bots.ConnectorMCP {
					customMCPs = append(customMCPs, ec)
				}
				if ec.Enabled {
					enabledMap[ec.Kind] = ec
				}
			}

			catalog := bots.ConnectorCatalog()
			var mcpMeta bots.ConnectorMeta
			for _, m := range catalog {
				if m.Kind == bots.ConnectorMCP {
					mcpMeta = m
					break
				}
			}
			cats := []struct {
				id       string
				labelKey string
			}{
				{"", "bots.apps.cat.all"},
				{"coding", "bots.apps.cat.coding"},
				{"messaging", "bots.apps.cat.messaging"},
				{"monitoring", "bots.apps.cat.monitoring"},
				{"docs", "bots.apps.cat.docs"},
				{"email", "bots.apps.cat.email"},
				{"support", "bots.apps.cat.support"},
				{"composio", "bots.apps.cat.composio"},
				{"custom", "bots.apps.cat.custom"},
			}

			var filtered []bots.ConnectorMeta
			var filteredMCPTemplate *bots.ConnectorMeta
			for _, m := range catalog {
				if st.connectorCategory != "" && m.Category != st.connectorCategory {
					continue
				}
				name := a.botConnectorName(m.Kind)
				desc := a.botConnectorDesc(m.Kind, m.Desc)
				if q != "" &&
					!strings.Contains(strings.ToLower(name+" "+desc+" "+string(m.Kind)), q) {
					continue
				}
				if m.Kind == bots.ConnectorMCP {
					mc := m
					filteredMCPTemplate = &mc
					continue
				}
				filtered = append(filtered, m)
			}

			var filteredCustomMCPs []bots.ConnectorConfig
			if st.connectorCategory == "" || st.connectorCategory == "custom" {
				for _, ec := range customMCPs {
					dispName := ec.DisplayName(a.botConnectorName(bots.ConnectorMCP))
					sub := strings.TrimSpace(ec.Target)
					if sub == "" {
						sub = strings.TrimSpace(ec.Settings["url"])
					}
					if strings.EqualFold(strings.TrimSpace(ec.Settings["transport"]), "stdio") || strings.TrimSpace(ec.Settings["command"]) != "" {
						cmd := strings.TrimSpace(ec.Settings["command"])
						if args := strings.TrimSpace(ec.Settings["args"]); args != "" {
							sub = cmd + " " + args
						} else if cmd != "" {
							sub = cmd
						}
					}
					if q != "" && !strings.Contains(strings.ToLower(dispName+" "+sub+" mcp"), q) {
						continue
					}
					filteredCustomMCPs = append(filteredCustomMCPs, ec)
				}
			}

			totalGridItems := len(filtered) + len(filteredCustomMCPs)
			if filteredMCPTemplate != nil {
				totalGridItems++
			}

			startConfig := func(meta bots.ConnectorMeta) {
				a.prepareConnectorForm(st, b, meta, "")
			}

			// Header: "Add apps to {BotName}" + close X
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Text(a.tf("bots.apps.title", map[string]any{"name": b.Name})).Style(
					s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
				)
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("conn-close-x").OnClick(func() {
					cancelConnectorOAuth(st)
					st.connectorEditingID = ""
					st.connectorOpen.Set(false)
				})
			})

			if st.connectorConfiguring == "" {
				// Search bar + "+ Add by URL" button
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						components.SearchInput(pal, st.connectorSearch, a.t("bots.apps.searchPlaceholder"), icons.search).Key("conn-search-input")
					})
					components.SecondaryButton(pal, a.t("bots.apps.addByURL"), icons.plus).Key("conn-add-by-url").OnClick(func() {
						if mcpMeta.Kind != "" {
							startConfig(mcpMeta)
						}
					})
				})

				// Category filter pills (Orca-style solid active monochrome pill)
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
					for _, c := range cats {
						cat := c
						active := st.connectorCategory == cat.id
						pill := ui.ButtonBase().Key("app-cat-"+cat.id).Label(a.t(cat.labelKey)).Style(
							s.Padding(5, 12), s.Radius(components.RadiusPill), s.Cursor(s.CursorPointer), components.HoverTransition,
						).OnClick(func() {
							st.connectorCategory = cat.id
							st.connectorConfiguring = ""
							st.connectorEditingID = ""
							a.bumpBotHostRev(host)
						})
						fg := pal.TextSecondary
						if active {
							pill.Style(s.Background(pal.PrimaryBg))
							fg = pal.PrimaryText
						} else {
							pill.Style(s.Background(pal.SurfaceMuted), s.Hover(s.Background(pal.SurfaceHover)))
						}
						pill.Children(func() {
							ui.Text(a.t(cat.labelKey)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
						})
					}
				})

				// Count header
				ui.Text(a.tf("bots.apps.count", map[string]any{"count": totalGridItems})).Style(
					s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted),
				)

				renderCatalogRow := func(m bots.ConnectorMeta) {
					isMulti := bots.IsMultiInstanceConnectorKind(m.Kind)
					_, isAdded := enabledMap[m.Kind]
					if isMulti {
						// Multi-instance Custom MCP template always stays addable; added instances render as their own rows.
						isAdded = false
					}
					hasShared := hasAdv && !isAdded && !isMulti && advHost.hasReusableConnector(m.Kind)
					name := a.botConnectorName(m.Kind)
					desc := a.botConnectorDesc(m.Kind, m.Desc)
					ui.Row().Key("app-row-"+string(m.Kind)).Style(
						s.Width(s.Fill), s.Padding(8, 10), s.Radius(12),
						s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
						s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
					).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
							renderBotAppIcon(pal, m.Kind, 36)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
									ui.Text(name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
									if hasShared && m.AuthMode != bots.ConnectorAuthNone {
										components.Badge(pal.SuccessBg, pal.Success, a.t("bots.apps.savedBadge"))
									}
								})
								ui.Text(desc).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
							})
						})
						btnLbl := a.t("bots.apps.addBtn")
						if isAdded {
							btnLbl = a.t("bots.apps.addedBtn")
						} else if hasAdv && !hasShared && (m.AuthMode == bots.ConnectorAuthOAuth || m.AuthMode == bots.ConnectorAuthLocalCLI) {
							btnLbl = a.t("bots.apps.signInBtn")
						}
						btn := ui.ButtonBase().Key("app-add-"+string(m.Kind)).Label(btnLbl+" "+name).Style(
							s.Padding(5, 13), s.Radius(components.RadiusPill), s.BorderWidth(1), s.NoShrink(true),
							s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), components.HoverTransition,
						).OnClick(func() {
							// Reuse host-level already-authenticated credentials in 1 click without re-login.
							if hasShared {
								cancelConnectorOAuth(st)
								st.connectorConfiguring = ""
								st.connectorEditingID = ""
								if _, err := advHost.attachSharedConnector(b.ID, m.Kind); err == nil {
									a.showToast(a.tf("bots.apps.reusedToast", map[string]any{"kind": name}))
									a.bumpBotHostRev(host)
									return
								}
							}
							// Zero-auth MCP apps (e.g. Context7) connect in 1 click without a token form.
							if !isAdded && m.AuthMode == bots.ConnectorAuthNone && m.DefaultMCPURL != "" {
								cancelConnectorOAuth(st)
								st.connectorConfiguring = ""
								st.connectorEditingID = ""
								host.configureConnector(b.ID, bots.ConnectorConfig{
									Kind:     m.Kind,
									Enabled:  true,
									Target:   m.DefaultMCPURL,
									Settings: map[string]string{"url": m.DefaultMCPURL, "auth": "none"},
								}, "", func(_ bots.ConnectorConfig) {
									a.showToast(a.tf("bots.toastConnectorEnabled", map[string]any{"kind": name}))
									a.bumpBotHostRev(host)
								})
								return
							}
							startConfig(m)
						})
						if isAdded {
							btn.Style(s.Background(pal.SuccessBg), s.BorderColor(pal.Success))
							btn.Children(func() {
								ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
								ui.Text(btnLbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true))
							})
						} else {
							btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)))
							btn.Children(func() {
								ui.Text(btnLbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							})
						}
					})
				}

				// 2-Column App Grid (steady height so switching to detail view never jumps modal size)
				ui.ScrollView().Key("conn-grid-scroll").Style(s.Width(s.Fill), s.Height(390)).Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(10), s.Padding(2, 4, 8, 2)).Children(func() {
						for _, metaItem := range filtered {
							renderCatalogRow(metaItem)
						}
						// Render each configured Custom MCP as its own individual item in the grid.
						for _, customItem := range filteredCustomMCPs {
							ec := customItem
							cKey := ec.Key()
							dispName := ec.DisplayName(a.botConnectorName(bots.ConnectorMCP))
							sub := strings.TrimSpace(ec.Target)
							if sub == "" {
								sub = strings.TrimSpace(ec.Settings["url"])
							}
							if strings.EqualFold(strings.TrimSpace(ec.Settings["transport"]), "stdio") || strings.TrimSpace(ec.Settings["command"]) != "" {
								cmd := strings.TrimSpace(ec.Settings["command"])
								if args := strings.TrimSpace(ec.Settings["args"]); args != "" {
									sub = cmd + " " + args
								} else if cmd != "" {
									sub = cmd
								}
							}
							if sub == "" {
								sub = a.botConnectorDesc(bots.ConnectorMCP, mcpMeta.Desc)
							}
							btnLbl := a.t("bots.apps.edit")
							if ec.Enabled {
								btnLbl = a.t("bots.apps.addedBtn")
							}
							ui.Row().Key("app-row-mcp-"+cKey).Style(
								s.Width(s.Fill), s.Padding(8, 10), s.Radius(12),
								s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10),
								s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
							).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
									renderBotAppIcon(pal, bots.ConnectorMCP, 36)
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Text(dispName).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
										ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
									})
								})
								btn := ui.ButtonBase().Key("app-edit-mcp-"+cKey).Label(btnLbl+" "+dispName).Style(
									s.Padding(5, 13), s.Radius(components.RadiusPill), s.BorderWidth(1), s.NoShrink(true),
									s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), components.HoverTransition,
								).OnClick(func() {
									a.prepareConnectorForm(st, b, mcpMeta, ec.ID)
								})
								if ec.Enabled {
									btn.Style(s.Background(pal.SuccessBg), s.BorderColor(pal.Success))
									btn.Children(func() {
										ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
										ui.Text(btnLbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true))
									})
								} else {
									btn.Style(s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)))
									btn.Children(func() {
										ui.Text(btnLbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
									})
								}
							})
						}
						if filteredMCPTemplate != nil {
							renderCatalogRow(*filteredMCPTemplate)
						}
					})
				})
				return
			}

			// Focused app configuration subview (replaces grid inside the modal without jumping height)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				components.GhostButton(pal, a.t("bots.apps.backToCatalog"), icons.arrowLeft, pal.TextSecondary, false).Key("conn-back-catalog").OnClick(func() {
					cancelConnectorOAuth(st)
					st.connectorConfiguring = ""
					st.connectorEditingID = ""
					a.bumpBotHostRev(host)
				})
			})
			if st.connectorConfiguring != "" {
				var confMeta bots.ConnectorMeta
				for _, m := range catalog {
					if m.Kind == st.connectorConfiguring {
						confMeta = m
						break
					}
				}
				isMultiConf := bots.IsMultiInstanceConnectorKind(confMeta.Kind)
				_, isAdded := enabledMap[confMeta.Kind]
				if isMultiConf {
					_, isAdded = existingByKey[st.connectorEditingID]
				}
				isLocalOAuth := hasAdv && confMeta.AuthMode == bots.ConnectorAuthOAuth
				isLocalCLI := hasAdv && confMeta.AuthMode == bots.ConnectorAuthLocalCLI
				showManualFields := !isLocalOAuth && !isLocalCLI || st.connectorShowAdvanced

				startBrowserOAuth := func() {
					if !hasAdv {
						return
					}
					if st.connectorOAuthCancel != nil {
						st.connectorOAuthCancel()
					}
					authCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
					st.connectorOAuthCancel = cancel
					st.connectorOAuthBusy = true
					botID := b.ID
					kind := confMeta.Kind
					editingID := st.connectorEditingID
					mcpURL := strings.TrimSpace(st.connectorURL.Peek())
					if mcpURL == "" {
						for _, p := range confMeta.MCPPresets {
							if st.connectorMCPPresets[strings.TrimSpace(p.URL)] {
								mcpURL = strings.TrimSpace(p.URL)
								break
							}
						}
					}
					customName := strings.TrimSpace(st.connectorCustomName.Peek())
					a.bumpBotHostRev(host)
					go func() {
						defer cancel()
						_, err := advHost.authorizeMCPConnectorWithID(authCtx, botID, kind, editingID, mcpURL, customName, nil)
						a.postOnUI(func() {
							st.connectorOAuthBusy = false
							st.connectorOAuthCancel = nil
							if err != nil {
								if !errors.Is(err, context.Canceled) {
									a.showToast(a.tf("bots.apps.oauthFailed", map[string]any{"err": err.Error()}))
								}
							} else {
								st.connectorConfiguring = ""
								st.connectorEditingID = ""
								toastName := a.botConnectorName(kind)
								if kind == bots.ConnectorMCP && customName != "" {
									toastName = customName
								}
								a.showToast(a.tf("bots.apps.oauthDone", map[string]any{"kind": toastName}))
							}
							a.bumpBotHostRev(host)
						})
					}()
				}

				startLocalCLIAuth := func() {
					if !hasAdv || st.connectorCLIBusy {
						return
					}
					st.connectorCLIBusy = true
					botID := b.ID
					kind := confMeta.Kind
					mcpURL := strings.TrimSpace(st.connectorURL.Peek())
					a.bumpBotHostRev(host)
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
						defer cancel()
						_, err := advHost.connectLocalCLIConnector(ctx, botID, kind, mcpURL, nil)
						a.postOnUI(func() {
							st.connectorCLIBusy = false
							if err != nil {
								a.showToast(a.tf("bots.apps.localCLIFailed", map[string]any{"err": err.Error()}))
							} else {
								st.connectorConfiguring = ""
								a.showToast(a.tf("bots.apps.oauthDone", map[string]any{"kind": a.botConnectorName(kind)}))
							}
							a.bumpBotHostRev(host)
						})
					}()
				}

				components.Card(pal).Key("conn-config-drawer").Style(s.Width(s.Fill), s.Padding(12, 14), s.Radius(14)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
								renderBotAppIcon(pal, confMeta.Kind, 24)
								ui.Text(a.botConnectorName(confMeta.Kind)).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
								badgeText := a.t("bots.conn.liveBadge")
								if isLocalOAuth {
									badgeText = a.t("bots.apps.localOAuthBadge")
								} else if isLocalCLI {
									badgeText = a.t("bots.apps.localCLIBadge")
								}
								components.Badge(pal.SuccessBg, pal.Success, badgeText)
							})
							components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("conn-drawer-close").OnClick(func() {
								cancelConnectorOAuth(st)
								st.connectorConfiguring = ""
								st.connectorEditingID = ""
								a.bumpBotHostRev(host)
							})
						})

						ui.ScrollView().Key("conn-config-body-scroll").Style(s.Width(s.Fill), s.MaxHeight(410)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(0, 2, 2, 0)).Children(func() {
								switch confMeta.Kind {
								case bots.ConnectorFeishu:
									a.renderConnectorSetupLink(pal, "conn-setup-feishu", confMeta.SetupURL)
									ui.Text(a.t("bots.modal.feishuCredsLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
									ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
										components.TextField(pal, "conn-feishu-appid", st.connectorAppID, "cli_xxxxxxxx").Style(s.Grow(1))
										components.TextField(pal, "conn-feishu-secret", st.connectorToken, a.t("bots.modal.feishuSecretPlaceholder")).Style(s.Grow(1))
									})
								case bots.ConnectorTelegram:
									a.renderConnectorSetupLink(pal, "conn-setup-telegram", confMeta.SetupURL)
									ui.Text(a.t("bots.modal.telegramCredsLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
									components.TextField(pal, "conn-tg-token", st.connectorToken, "123456:ABC-DEF...")
								case bots.ConnectorWebhook:
									components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
										ui.Text(a.t("bots.modal.webhookNote")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
									})
								default:
									if isLocalOAuth {
										components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
											ui.Text(a.tf("bots.apps.localOAuthNote", map[string]any{"name": a.botConnectorName(confMeta.Kind)})).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
										})
									} else if isLocalCLI {
										components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
											ui.Text(a.t("bots.apps.localCLINote")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
										})
									}
									hasCLIMode := hasAdv && len(confMeta.CLIs) > 0
									if showManualFields {
										if hasCLIMode {
											components.Segmented(pal, st.connectorMode, true, a.t("bots.apps.modeMCP"), a.t("bots.apps.modeCLI"))
										}
										if hasCLIMode && st.connectorMode.Get() == 1 {
											a.renderConnectorCLIModePanel(pal, st, confMeta)
										} else {
											a.renderConnectorSetupLink(pal, "conn-setup-"+string(confMeta.Kind), confMeta.SetupURL)
											isStdio := confMeta.Kind == bots.ConnectorMCP && st.connectorMCPTransport.Get() == 1
											if confMeta.Kind == bots.ConnectorMCP {
												components.Segmented(pal, st.connectorMCPTransport, false, a.t("bots.apps.mcpHTTP"), a.t("bots.apps.mcpStdio"))
												components.TextField(pal, "conn-mcp-name", st.connectorCustomName, a.t("bots.apps.customNamePlaceholder"))
											}
											if isStdio {
												ui.Text(a.t("bots.apps.mcpCmdLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
												components.TextField(pal, "conn-mcp-cmd", st.connectorMCPCmd, "npx / uvx / /usr/local/bin/mcp-server")
												ui.Text(a.t("bots.apps.mcpArgsLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
												components.TextField(pal, "conn-mcp-args", st.connectorMCPArgs, "-y @modelcontextprotocol/server-filesystem /path")
												ui.Text(a.t("bots.apps.mcpEnvLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
												components.TextField(pal, "conn-mcp-env", st.connectorToken, "API_KEY=... (Keychain)")
											} else {
												if hasAdv && len(confMeta.MCPPresets) > 0 {
													a.renderConnectorMCPPresetsPanel(pal, st, confMeta)
													ui.Text(a.t("bots.apps.mcpCustomURLLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
												} else {
													ui.Text(a.t("bots.apps.mcpURLLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
												}
												components.TextField(pal, "conn-mcp-url", st.connectorURL, "https://mcp.example.com/mcp")
												ui.Text(a.t("bots.apps.tokenOptionalLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
												components.TextField(pal, "conn-mcp-token", st.connectorToken, "Bearer token / API key (Keychain)")
											}
										}
									}
									if hasAdv && st.connectorOAuthBusy {
										components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
											ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
												ui.Row().Style(s.Align(s.Center), s.Gap(7), s.MinWidth(0)).Children(func() {
													ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
													ui.Text(a.t("bots.apps.oauthWaiting")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
												})
												components.GhostButton(pal, a.t("bots.apps.oauthCancel"), nil, pal.Danger, false).Key("conn-oauth-cancel").OnClick(func() {
													cancelConnectorOAuth(st)
													a.bumpBotHostRev(host)
												})
											})
										})
									}
								}
							})
						})

						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
								if isAdded {
									components.GhostButton(pal, a.t("bots.apps.disconnect"), icons.trash, pal.Danger, false).Key("conn-drawer-remove").OnClick(func() {
										host.removeConnectorByID(b.ID, confMeta.Kind, st.connectorEditingID, func() {
											st.connectorConfiguring = ""
											st.connectorEditingID = ""
											a.bumpBotHostRev(host)
										})
									})
								}
								if isLocalOAuth || isLocalCLI {
									toggleLbl := a.t("bots.apps.advancedToggle")
									if len(confMeta.CLIs) > 0 {
										toggleLbl = a.t("bots.apps.advancedToggleCLI")
									}
									if st.connectorShowAdvanced {
										toggleLbl = a.t("bots.apps.advancedHide")
									}
									components.GhostButton(pal, toggleLbl, nil, pal.TextSecondary, false).Key("conn-advanced-toggle").OnClick(func() {
										st.connectorShowAdvanced = !st.connectorShowAdvanced
										a.bumpBotHostRev(host)
									})
								}
							})
							ui.Row().Style(s.Gap(8)).Children(func() {
								components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("conn-drawer-cancel").OnClick(func() {
									cancelConnectorOAuth(st)
									st.connectorConfiguring = ""
									st.connectorEditingID = ""
									a.bumpBotHostRev(host)
								})
								switch {
								case isLocalOAuth && !st.connectorShowAdvanced:
									if !st.connectorOAuthBusy {
										components.PrimaryButton(pal, a.t("bots.apps.oauthBtn"), icons.external).Key("conn-oauth-btn").OnClick(startBrowserOAuth)
									}
								case isLocalCLI && !st.connectorShowAdvanced:
									components.PrimaryButton(pal, a.t("bots.apps.localCLIBtn"), icons.terminal).Key("conn-cli-btn").OnClick(startLocalCLIAuth)
								default:
									isCLIModeSave := hasAdv && len(confMeta.CLIs) > 0 && showManualFields && st.connectorMode.Get() == 1
									if isCLIModeSave {
										components.PrimaryButton(pal, a.t("bots.apps.cliEnableBtn"), icons.terminal).Key("conn-enable").OnClick(func() {
											var bins []string
											for _, sp := range confMeta.CLIs {
												if st.connectorCLIBins[sp.Binary] {
													bins = append(bins, sp.Binary)
												}
											}
											if len(bins) == 0 {
												a.showToast(a.t("bots.apps.cliSelectAtLeastOne"))
												return
											}
											if _, err := advHost.enableCLIConnectors(b.ID, confMeta.Kind, bins); err != nil {
												a.showToast(err.Error())
												return
											}
											st.connectorConfiguring = ""
											a.showToast(a.tf("bots.toastConnectorEnabled", map[string]any{"kind": a.botConnectorName(confMeta.Kind)}))
											a.bumpBotHostRev(host)
										})
										break
									}
									isStdioSave := confMeta.Kind == bots.ConnectorMCP && st.connectorMCPTransport.Get() == 1
									// Only offer browser OAuth when an MCP endpoint URL is present; otherwise
									// AuthorizeMCPConnector fails immediately with a missing-URL error.
									hasMCPURL := strings.TrimSpace(st.connectorURL.Get()) != ""
									if !hasMCPURL && confMeta.AuthMode == bots.ConnectorAuthOAuth && len(st.connectorMCPPresets) > 0 {
										hasMCPURL = true
									}
									if hasAdv && !isStdioSave && hasMCPURL && (confMeta.AuthMode == bots.ConnectorAuthOAuth || confMeta.AuthMode == bots.ConnectorAuthToken) {
										if !st.connectorOAuthBusy {
											components.SecondaryButton(pal, a.t("bots.apps.oauthBtn"), icons.external).Key("conn-oauth-btn").OnClick(startBrowserOAuth)
										}
									}
									components.PrimaryButton(pal, a.t("bots.apps.connectSave"), icons.check).Key("conn-enable").OnClick(func() {
										// Start from any existing connector config so HookID, SecretRef, and
										// non-form Settings (such as custom api_base for Lark/Telegram) survive edits.
										// For multi-instance Custom MCP, only inherit an existing entry when editing it.
										cfg := bots.ConnectorConfig{
											Kind:    confMeta.Kind,
											Enabled: true,
										}
										settings := map[string]string{}
										if isMultiConf {
											if st.connectorEditingID != "" {
												if prev, ok := existingByKey[st.connectorEditingID]; ok {
													cfg = prev
													cfg.Kind = confMeta.Kind
													cfg.Enabled = true
													if len(prev.Settings) > 0 {
														settings = maps.Clone(prev.Settings)
													}
												} else {
													cfg.ID = st.connectorEditingID
												}
											}
										} else if prev, ok := existingByKind[confMeta.Kind]; ok {
											cfg = prev
											cfg.Kind = confMeta.Kind
											cfg.Enabled = true
											if len(prev.Settings) > 0 {
												settings = maps.Clone(prev.Settings)
											}
										}
										target := cfg.Target
										if confMeta.Kind == bots.ConnectorFeishu && strings.TrimSpace(st.connectorAppID.Peek()) != "" {
											settings["app_id"] = strings.TrimSpace(st.connectorAppID.Peek())
										}
										if confMeta.Kind == bots.ConnectorMCP && st.connectorMCPTransport.Peek() == 1 {
											cmd := strings.TrimSpace(st.connectorMCPCmd.Peek())
											if cmd != "" {
												delete(settings, "url")
												delete(settings, "urls")
												settings["transport"] = "stdio"
												settings["command"] = cmd
												target = cmd
												if args := strings.TrimSpace(st.connectorMCPArgs.Peek()); args != "" {
													settings["args"] = args
												} else {
													delete(settings, "args")
												}
											}
										} else {
											if confMeta.Kind == bots.ConnectorMCP {
												delete(settings, "transport")
												delete(settings, "command")
												delete(settings, "args")
											}
											seen := map[string]bool{}
											var allURLs []string
											addURL := func(raw string) {
												u := strings.TrimSpace(raw)
												if u == "" || seen[u] {
													return
												}
												seen[u] = true
												allURLs = append(allURLs, u)
											}
											if hasAdv {
												for _, p := range confMeta.MCPPresets {
													if st.connectorMCPPresets[strings.TrimSpace(p.URL)] {
														addURL(p.URL)
													}
												}
											}
											for _, line := range strings.Split(st.connectorURL.Peek(), "\n") {
												for _, part := range strings.Split(line, ",") {
													addURL(part)
												}
											}
											if len(allURLs) > 0 {
												settings["url"] = allURLs[0]
												target = allURLs[0]
												if len(allURLs) > 1 {
													settings["urls"] = strings.Join(allURLs, "\n")
												} else {
													delete(settings, "urls")
												}
											} else if confMeta.Kind != bots.ConnectorWebhook && confMeta.Kind != bots.ConnectorFeishu && confMeta.Kind != bots.ConnectorTelegram {
												delete(settings, "url")
												delete(settings, "urls")
											}
										}
										if confMeta.Kind == bots.ConnectorMCP {
											if nm := strings.TrimSpace(st.connectorCustomName.Peek()); nm != "" {
												settings["name"] = nm
											} else {
												delete(settings, "name")
											}
										}
										cfg.Target = target
										cfg.Settings = settings
										if hasAdv {
											endpointTokens := map[string]string{}
											for _, p := range confMeta.MCPPresets {
												u := strings.TrimSpace(p.URL)
												if !st.connectorMCPPresets[u] {
													continue
												}
												if sig := st.connectorPresetTokens[u]; sig != nil {
													if tok := strings.TrimSpace(sig.Peek()); tok != "" {
														endpointTokens[u] = tok
													}
												}
											}
											if _, err := advHost.configureConnectorWithEndpointSecrets(b.ID, cfg, st.connectorToken.Peek(), endpointTokens); err != nil {
												a.showToast(err.Error())
												a.bumpBotHostRev(host)
												return
											}
											st.connectorConfiguring = ""
											st.connectorEditingID = ""
											toastName := cfg.DisplayName(a.botConnectorName(confMeta.Kind))
											a.showToast(a.tf("bots.toastConnectorEnabled", map[string]any{"kind": toastName}))
											a.bumpBotHostRev(host)
											return
										}
										host.configureConnector(b.ID, cfg, st.connectorToken.Peek(), func(saved bots.ConnectorConfig) {
											st.connectorConfiguring = ""
											st.connectorEditingID = ""
											toastName := saved.DisplayName(a.botConnectorName(confMeta.Kind))
											a.showToast(a.tf("bots.toastConnectorEnabled", map[string]any{"kind": toastName}))
											a.bumpBotHostRev(host)
										})
									})
								}
							})
						})
					})
				})
			}
		})
	})
}

func (a *App) renderConnectorSetupLink(pal components.Palette, key, setupURL string) {
	setupURL = strings.TrimSpace(setupURL)
	if setupURL == "" {
		return
	}
	components.Inset(pal).Key(key+"-box").Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(a.t("bots.apps.setupURLLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				ui.ButtonBase().Key(key+"-url").Label(setupURL).Style(
					s.Cursor(s.CursorPointer), s.Align(s.Center), s.Justify(s.Start), s.Gap(4), s.MinWidth(0), s.Width(s.Fill),
					s.Radius(6), s.Padding(1, 0), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
				).OnClick(func() {
					a.openExternalURL(setupURL)
				}).Children(func() {
					ui.Text(setupURL).Style(
						s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Link), s.SingleLine(true), s.MinWidth(0),
					)
				})
			})
			components.GhostButton(pal, a.t("bots.apps.openSetupPage"), icons.external, pal.Link, false).Key(key + "-open").OnClick(func() {
				a.openExternalURL(setupURL)
			})
		})
	})
}

func (a *App) renderConnectorCheckbox(pal components.Palette, checked bool) {
	if checked {
		ui.Box().Style(
			s.Width(15), s.Height(15), s.Radius(4), s.Background(pal.PrimaryBg),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		).Children(func() {
			ui.Icon(icons.check).Style(s.FontSize(10), s.TextColor(pal.PrimaryText))
		})
		return
	}
	ui.Box().Style(
		s.Width(15), s.Height(15), s.Radius(4), s.BorderWidth(1),
		s.BorderColor(pal.BorderStrong), s.Background(pal.Surface), s.NoShrink(true),
	)
}

func (a *App) renderConnectorMCPPresetsPanel(pal components.Palette, st *botsUIState, confMeta bots.ConnectorMeta) {
	if len(confMeta.MCPPresets) == 0 {
		return
	}
	if st.connectorMCPPresets == nil {
		st.connectorMCPPresets = map[string]bool{}
	}
	ui.Text(a.t("bots.apps.mcpPresetsLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
	ui.Box().Key("conn-mcp-presets-grid").Style(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(6)).Children(func() {
		for _, preset := range confMeta.MCPPresets {
			p := preset
			u := strings.TrimSpace(p.URL)
			checked := st.connectorMCPPresets[u]
			bg := pal.Surface
			border := pal.Border
			if checked {
				bg = pal.SurfaceMuted
				border = pal.BorderStrong
			}
			shortHost := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
			ui.ButtonBase().Key("conn-mcp-preset-"+p.ID).Label(p.Label).Style(
				s.Width(s.Fill), s.Padding(7, 9), s.Radius(9), s.BorderWidth(1),
				s.Background(bg), s.BorderColor(border),
				s.Align(s.Center), s.Justify(s.Start), s.Gap(8),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition,
			).OnClick(func() {
				if st.connectorMCPPresets[u] {
					delete(st.connectorMCPPresets, u)
				} else {
					st.connectorMCPPresets[u] = true
				}
				a.bumpBotHostRev(a.activeBotHost())
			}).Children(func() {
				a.renderConnectorCheckbox(pal, checked)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(p.Label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Text(shortHost).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})
			})
		}
	})

	var checkedPresets []bots.ConnectorMCPServerPreset
	for _, p := range confMeta.MCPPresets {
		if st.connectorMCPPresets[strings.TrimSpace(p.URL)] {
			checkedPresets = append(checkedPresets, p)
		}
	}
	if len(checkedPresets) > 0 {
		if st.connectorPresetTokens == nil {
			st.connectorPresetTokens = map[string]*ui.Signal[string]{}
		}
		components.Inset(pal).Key("conn-mcp-preset-tokens").Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(a.t("bots.apps.mcpPerEndpointTokensLabel")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				for _, preset := range checkedPresets {
					p := preset
					u := strings.TrimSpace(p.URL)
					sig := st.connectorPresetTokens[u]
					if sig == nil {
						sig = ui.NewSignal("")
						st.connectorPresetTokens[u] = sig
					}
					ui.Row().Key("conn-mcp-preset-tok-row-"+p.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(p.Label).Style(s.Width(116), s.NoShrink(true), s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						components.TextField(pal, "conn-mcp-preset-tok-"+p.ID, sig, a.t("bots.apps.mcpPresetTokenPlaceholder")).Style(s.Grow(1))
					})
				}
			})
		})
	}
}

func (a *App) probeConnectorCLIsAsync(kind bots.ConnectorKind, keepExistingBin bool) {
	host := a.activeBotHost()
	if _, ok := host.(botAdvancedConnectorsHost); !ok {
		return
	}
	st := a.activeBotsState()
	st.connectorCLIProbeSeq++
	seq := st.connectorCLIProbeSeq
	st.connectorCLIProbeKind = kind
	st.connectorCLIProbeBusy = true
	specs := bots.ConnectorCLIsForKind(kind)
	placeholders := make([]bots.ConnectorCLIStatus, 0, len(specs))
	for _, sp := range specs {
		placeholders = append(placeholders, bots.ConnectorCLIStatus{Spec: sp})
	}
	st.connectorCLIStatuses = placeholders
	probeFn := a.probeConnectorCLIsFunc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var statuses []bots.ConnectorCLIStatus
		if probeFn != nil {
			statuses = probeFn(ctx, kind)
		} else {
			statuses = bots.ProbeConnectorCLIs(ctx, kind, nil, nil)
		}
		a.postOnUI(func() {
			if st.connectorCLIProbeSeq != seq || st.connectorCLIProbeKind != kind {
				return
			}
			st.connectorCLIProbeBusy = false
			st.connectorCLIStatuses = statuses
			if !keepExistingBin {
				// Auto-check every authenticated CLI (falling back to all installed CLIs, or the first candidate).
				next := map[string]bool{}
				for _, sItem := range statuses {
					if sItem.Installed && sItem.Authenticated {
						next[sItem.Spec.Binary] = true
					}
				}
				if len(next) == 0 {
					for _, sItem := range statuses {
						if sItem.Installed {
							next[sItem.Spec.Binary] = true
						}
					}
				}
				if len(next) == 0 && len(statuses) > 0 {
					next[statuses[0].Spec.Binary] = true
				}
				st.connectorCLIBins = next
			}
			a.bumpBotHostRev(host)
		})
	}()
}

func (a *App) renderConnectorCLIModePanel(pal components.Palette, st *botsUIState, confMeta bots.ConnectorMeta) {
	components.Inset(pal).Key("conn-cli-mode-note").Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
		ui.Text(a.t("bots.apps.cliModeNote")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
	})

	statuses := st.connectorCLIStatuses
	if st.connectorCLIProbeKind != confMeta.Kind || len(statuses) == 0 {
		statuses = make([]bots.ConnectorCLIStatus, 0, len(confMeta.CLIs))
		for _, sp := range confMeta.CLIs {
			statuses = append(statuses, bots.ConnectorCLIStatus{Spec: sp})
		}
	}
	if st.connectorCLIBins == nil {
		st.connectorCLIBins = map[string]bool{}
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		for _, item := range statuses {
			cliSt := item
			sp := cliSt.Spec
			isSel := st.connectorCLIBins[sp.Binary]
			bg := pal.Surface
			border := pal.Border
			if isSel {
				bg = pal.SurfaceMuted
				border = pal.BorderStrong
			}
			ui.Row().Key("conn-cli-row-"+sp.Binary).Style(
				s.Width(s.Fill), s.Padding(8, 10), s.Radius(10), s.BorderWidth(1),
				s.Background(bg), s.BorderColor(border), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8),
			).Children(func() {
				ui.ButtonBase().Key("conn-cli-pick-"+sp.Binary).Label(sp.Label).Style(
					s.Grow(1), s.MinWidth(0), s.Cursor(s.CursorPointer), s.Align(s.Center), s.Justify(s.Start), s.Gap(8),
				).OnClick(func() {
					if st.connectorCLIBins[sp.Binary] {
						delete(st.connectorCLIBins, sp.Binary)
					} else {
						st.connectorCLIBins[sp.Binary] = true
					}
					a.bumpBotHostRev(a.activeBotHost())
				}).Children(func() {
					a.renderConnectorCheckbox(pal, isSel)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
							ui.Text(sp.Label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							if st.connectorCLIProbeBusy {
								ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextMuted))
								ui.Text(a.t("bots.apps.cliChecking")).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
							} else if cliSt.Installed && cliSt.Authenticated {
								components.Badge(pal.SuccessBg, pal.Success, a.t("bots.apps.cliReady"))
							} else if cliSt.Installed {
								components.Badge(pal.WarningBg, pal.Warning, a.t("bots.apps.cliNeedLogin"))
							} else {
								components.Badge(pal.SurfaceHover, pal.TextMuted, a.t("bots.apps.cliNotInstalled"))
							}
						})
						hintText := sp.LoginHint
						hintColor := pal.TextMuted
						if !st.connectorCLIProbeBusy && cliSt.Installed && cliSt.Authenticated && cliSt.AccountHint != "" {
							hintText = cliSt.AccountHint
							hintColor = pal.TextSecondary
						}
						if hintText != "" {
							ui.Text(hintText).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(hintColor), s.SingleLine(true))
						}
					})
				})
				if sp.InstallURL != "" {
					components.GhostButton(pal, a.t("bots.apps.cliInstallLink"), icons.external, pal.Link, false).Key("conn-cli-docs-" + sp.Binary).OnClick(func() {
						a.openExternalURL(sp.InstallURL)
					})
				}
			})
		}
	})

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		components.GhostButton(pal, a.t("bots.apps.cliRecheck"), icons.refresh, pal.TextSecondary, false).Key("conn-cli-recheck").OnClick(func() {
			a.probeConnectorCLIsAsync(confMeta.Kind, true)
			a.bumpBotHostRev(a.activeBotHost())
		})
	})
}

func (a *App) renderImportBotModal(pal components.Palette, host botHost, st *botsUIState) {
	impHost, ok := host.(botImportHost)
	if !ok {
		return
	}
	components.Modal(pal, st.importOpen, 520, a.t("bots.modal.importTitle"), func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			dir := bots.ExpandHomePath(st.importDir.Get())
			components.Inset(pal).Style(s.Padding(9, 12)).Children(func() {
				ui.Text(a.t("bots.modal.importHint")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
			})
			ui.Text(a.t("bots.modal.importDirLabel")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			components.TextField(pal, "import-bot-dir", st.importDir, "~/.orca/bots")

			cands := bots.DiscoverOrcaBots(dir)
			if len(cands) == 0 {
				components.Inset(pal).Style(s.Padding(12)).Children(func() {
					ui.Text(a.t("bots.modal.importNone")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
			} else {
				for _, cand := range cands {
					c := cand
					components.Card(pal).Style(s.Padding(10, 12)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(c.Name+" ("+c.Slug+")").Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
								ui.Text(a.tf("bots.modal.importCandidateSummary", map[string]any{
									"memories":    c.MemoryCount,
									"automations": c.AutomationCount,
									"secrets":     len(c.SkippedSecrets),
								})).Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
							})
							components.PrimaryButton(pal, a.t("bots.modal.importBtn"), icons.refresh).Key("imp-btn-" + c.Slug).OnClick(func() {
								b, _, err := impHost.importFromDir(c.Source, c.Path, "Owner", "claude", "")
								if err != nil {
									a.showToast(err.Error())
									return
								}
								st.importOpen.Set(false)
								chatID := ""
								if len(b.Chats) > 0 {
									chatID = b.Chats[0].ID
								}
								a.openBotChat(b.ID, chatID)
								a.showToast(a.tf("bots.toastImported", map[string]any{"name": b.Name}))
							})
						})
					})
				}
			}

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("common.close"), nil).Key("import-bot-close").OnClick(func() {
					st.importOpen.Set(false)
				})
				if dir != "" && len(cands) == 0 {
					components.PrimaryButton(pal, a.t("bots.modal.importDirectBtn"), icons.refresh).Key("import-bot-direct").OnClick(func() {
						b, _, err := impHost.importFromDir("folder", filepath.Clean(dir), "Owner", "claude", "")
						if err != nil {
							a.showToast(err.Error())
							return
						}
						st.importOpen.Set(false)
						chatID := ""
						if len(b.Chats) > 0 {
							chatID = b.Chats[0].ID
						}
						a.openBotChat(b.ID, chatID)
						a.showToast(a.tf("bots.toastImported", map[string]any{"name": b.Name}))
					})
				}
			})
		})
	})
}

func (a *App) renderMoveWorktreeModal(pal components.Palette, host botHost, st *botsUIState) {
	mvHost, ok := host.(botMoveWorkerHost)
	if !ok {
		return
	}
	components.Modal(pal, st.moveWtOpen, 420, a.t("bots.modal.moveTitle"), func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			b := host.botByID(st.moveWtBotID)
			if b == nil {
				return
			}
			for _, chItem := range b.Chats {
				ch := chItem
				components.SecondaryButton(pal, a.botChatOriginLabel(ch.Origin)+" · "+a.botChatTitleLabel(ch.Title), nil).Key("move-target-" + ch.ID).Style(s.Width(s.Fill)).OnClick(func() {
					if err := mvHost.moveWorkerToChat(b.ID, st.moveWtWorkerID, ch.ID); err == nil {
						st.moveWtOpen.Set(false)
						a.showToast(a.tf("bots.toastMoved", map[string]any{"chat": a.botChatTitleLabel(ch.Title)}))
					}
				})
			}
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				components.GhostButton(pal, a.t("common.cancel"), nil, pal.TextSecondary, false).Key("move-cancel").OnClick(func() {
					st.moveWtOpen.Set(false)
				})
			})
		})
	})
}

func (a *App) renderSimInboundModal(pal components.Palette, host botHost, st *botsUIState) {
	simHost, ok := host.(botSimulateHost)
	if !ok {
		return
	}
	components.Modal(pal, st.simOpen, 480, a.t("bots.modal.simTitle"), func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			channels := []struct {
				kind  bots.ConnectorKind
				label string
				key   string
			}{
				{bots.ConnectorFeishu, "Feishu #oncall", "feishu:oncall"},
				{bots.ConnectorTelegram, "Telegram DM", "tg:dm"},
				{bots.ConnectorWebhook, "Webhook · ci-alert", "webhook:ci-alert"},
				{bots.ConnectorSlack, "Slack #eng", "slack:eng"},
			}
			senders := []struct {
				id    string
				name  string
				label string
			}{
				{"owner", "Owner", a.t("bots.simOwner")},
				{"stranger", "Alex (Unlisted)", a.t("bots.simStranger")},
			}
			if st.simChanSig == nil {
				st.simChanSig = ui.NewSignal(st.simChanIdx)
			}
			if st.simSendSig == nil {
				st.simSendSig = ui.NewSignal(st.simSendIdx)
			}
			chIdx := st.simChanSig.Get()
			if chIdx < 0 || chIdx >= len(channels) {
				chIdx = 0
			}
			sdIdx := st.simSendSig.Get()
			if sdIdx < 0 || sdIdx >= len(senders) {
				sdIdx = 0
			}
			ch := channels[chIdx]
			sd := senders[sdIdx]

			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				components.Segmented(pal, st.simChanSig, true, "Feishu", "Telegram", "Webhook", "Slack")
				components.Segmented(pal, st.simSendSig, true, a.t("bots.simOwner"), a.t("bots.simStranger"))
			})
			components.TextField(pal, "sim-text-input", st.simText, "@scout investigate webhook 500")

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("sim-cancel").OnClick(func() {
					st.simOpen.Set(false)
				})
				components.PrimaryButton(pal, a.t("bots.modal.simTrigger"), icons.sparkles).Key("sim-trigger").OnClick(func() {
					b := activeBotForHost(host, st)
					if b == nil {
						return
					}
					res, err := simHost.simulateInbound(context.Background(), bots.InboundEvent{
						BotID:        b.ID,
						Connector:    ch.kind,
						ChannelLabel: ch.label,
						ExternalKey:  ch.key,
						SenderID:     sd.id,
						SenderName:   sd.name,
						Text:         st.simText.Peek(),
					})
					st.simOpen.Set(false)
					if errors.Is(err, bots.ErrUnauthorizedSender) {
						firstChat := ""
						if len(b.Chats) > 0 {
							firstChat = b.Chats[0].ID
						}
						a.openBotChat(b.ID, firstChat)
						a.showToast(a.t("bots.toastBlocked"))
						return
					}
					if err == nil && res.Allowed {
						a.openBotChat(b.ID, res.ChatID)
						a.showToast(a.tf("bots.toastInboundAccepted", map[string]any{"channel": ch.label}))
					}
				})
			})
		})
	})
}

func (a *App) syncAvatarStudioFromSpec(raw string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	_, allowImage := host.(botAvatarImageHost)
	spec := parseBotAvatarSpec(raw)
	st.avatarBgHex = spec.bgHex
	switch spec.kind {
	case "file":
		if allowImage {
			st.avatarTab.Set(2)
		} else {
			st.avatarTab.Set(0)
		}
	case "badge":
		st.avatarTab.Set(1)
		st.avatarBadgeText.Set(spec.badgeTxt)
	default:
		st.avatarTab.Set(0)
	}
}

func (a *App) openEditBotAvatarModal(botID string) {
	host := a.activeBotHost()
	st := a.activeBotsState()
	b := host.botByID(botID)
	if b == nil {
		return
	}
	st.avatarEditBotID = b.ID
	st.avatarDraft = b.Avatar
	a.syncAvatarStudioFromSpec(b.Avatar)
	st.avatarOpen.Set(true)
	a.bumpBotHostRev(host)
}

func (a *App) pickBotAvatarImage(onPath func(string)) {
	if onPath == nil {
		return
	}
	if a.pickFilesFunc != nil {
		paths, err := a.pickFilesFunc()
		if err == nil && len(paths) > 0 && isImagePath(paths[0]) {
			onPath(paths[0])
		}
		return
	}
	title := a.t("bots.avatar.pickImageBtn")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   a.Win,
			Title:    title,
			Multiple: false,
			Filters: []mygo.FileFilter{
				{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "webp", "gif"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		p := normalizeLocalFilePath(paths[0])
		if p == "" || !isImagePath(p) {
			return
		}
		a.postOnUI(func() {
			onPath(p)
		})
	}()
}

// renderBotAvatarStudio renders the unified 3-mode avatar customizer:
// 12 cohesive mascots + 10 curated background colors, custom Emoji/Monogram badge,
// or local image upload.
func (a *App) renderBotAvatarStudio(
	pal components.Palette,
	st *botsUIState,
	keyPrefix string,
	currentSpec string,
	onChange func(string),
	onPickImage func(),
) {
	parsed := parseBotAvatarSpec(currentSpec)
	activeBg := st.avatarBgHex
	if activeBg == "" {
		activeBg = parsed.bgHex
	}
	if activeBg == "" {
		activeBg = botAvatarBgSwatches[0]
	}

	allowImage := onPickImage != nil
	components.Inset(pal).Key("av-studio-"+keyPrefix).Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			if allowImage {
				components.Segmented(pal, st.avatarTab, true,
					a.t("bots.avatar.tabMascot"),
					a.t("bots.avatar.tabBadge"),
					a.t("bots.avatar.tabImage"),
				)
			} else {
				components.Segmented(pal, st.avatarTab, true,
					a.t("bots.avatar.tabMascot"),
					a.t("bots.avatar.tabBadge"),
				)
			}

			tab := st.avatarTab.Get()
			if !allowImage && tab > 1 {
				tab = 0
			}
			if tab == 0 || tab == 1 {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Text(a.t("bots.avatar.bgLabel")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						for _, hexColor := range botAvatarBgSwatches {
							bgHex := hexColor
							sel := strings.EqualFold(activeBg, bgHex)
							dot := ui.ButtonBase().Key("av-bg-"+keyPrefix+"-"+bgHex).Label(bgHex).Style(
								s.Width(20), s.Height(20), s.Radius(components.RadiusPill),
								s.Background(s.Hex(bgHex)), s.BorderWidth(2), s.Cursor(s.CursorPointer),
								components.PressScale(0.92),
							).OnClick(func() {
								st.avatarBgHex = bgHex
								if tab == 0 {
									mcID := parsed.mascotID
									if mcID == "" {
										mcID = botMascots[0].ID
									}
									onChange(encodeBotMascotAvatar(mcID, bgHex))
								} else {
									onChange(encodeBotBadgeAvatar(st.avatarBadgeText.Peek(), bgHex))
								}
							})
							if sel {
								dot.Style(s.BorderColor(pal.Text))
							} else {
								dot.Style(s.BorderColor(pal.Border))
							}
						}
					})
				})
			}

			switch tab {
			case 0:
				ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(6, s.Fr(1))), s.Gap(6)).Children(func() {
					for _, m := range botMascots {
						mc := m
						specForTile := encodeBotMascotAvatar(mc.ID, activeBg)
						sel := parsed.kind == "mascot" && parsed.mascotID == mc.ID
						tile := ui.ButtonBase().Key("pick-av-"+keyPrefix+"-"+mc.ID).Label(mc.ID).Style(
							s.Padding(3), s.Radius(13), s.BorderWidth(2), s.Cursor(s.CursorPointer),
							s.Align(s.Center), s.Justify(s.Center),
						).OnClick(func() {
							onChange(specForTile)
						})
						if sel {
							tile.Style(s.BorderColor(pal.Text))
						} else {
							tile.Style(s.BorderColor(s.Transparent), s.Hover(s.BorderColor(pal.BorderStrong)))
						}
						tile.Children(func() {
							a.renderBotAvatar(pal, specForTile, 40, nil)
						})
					}
				})
			case 1:
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					components.TextField(pal, "av-badge-input-"+keyPrefix, st.avatarBadgeText, a.t("bots.avatar.badgePlaceholder")).
						Style(s.Grow(1))
					components.SecondaryButton(pal, a.t("common.apply"), nil).Key("av-badge-apply-" + keyPrefix).OnClick(func() {
						onChange(encodeBotBadgeAvatar(st.avatarBadgeText.Peek(), activeBg))
					})
				})
				ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(6, s.Fr(1))), s.Gap(6)).Children(func() {
					for _, em := range botAvatarQuickEmojis {
						glyph := em
						specForTile := encodeBotBadgeAvatar(glyph, activeBg)
						sel := parsed.kind == "badge" && parsed.badgeTxt == glyph
						tile := ui.ButtonBase().Key("pick-em-"+keyPrefix+"-"+glyph).Label(glyph).Style(
							s.Padding(3), s.Radius(12), s.BorderWidth(2), s.Cursor(s.CursorPointer),
							s.Align(s.Center), s.Justify(s.Center),
						).OnClick(func() {
							st.avatarBadgeText.Set(glyph)
							onChange(specForTile)
						})
						if sel {
							tile.Style(s.BorderColor(pal.Text))
						} else {
							tile.Style(s.BorderColor(s.Transparent), s.Hover(s.BorderColor(pal.BorderStrong)))
						}
						tile.Children(func() {
							a.renderBotAvatar(pal, specForTile, 36, nil)
						})
					}
				})
			default:
				if !allowImage {
					return
				}
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
					ui.Text(a.t("bots.avatar.imageHint")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.Grow(1), s.MinWidth(0))
					components.SecondaryButton(pal, a.t("bots.avatar.pickImageBtn"), icons.paperclip).Key("av-pick-img-" + keyPrefix).OnClick(onPickImage)
				})
			}
		})
	})
}

func (a *App) renderEditBotAvatarModal(pal components.Palette, host botHost, st *botsUIState) {
	components.Modal(pal, st.avatarOpen, 440, "", func() {
		ui.Dynamic(func() {
			watchBotHostRev(host)
			if st.avatarEditBotID == "" {
				return
			}
			b := host.botByID(st.avatarEditBotID)
			if b == nil {
				return
			}
			var onPickImg func()
			if _, ok := host.(botAvatarImageHost); ok {
				onPickImg = func() {
					a.pickBotAvatarImage(func(path string) {
						st.avatarDraft = "file:" + path
						a.bumpBotHostRev(host)
					})
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(a.t("bots.avatar.title")).Style(
					s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text),
				)
				components.IconButton(pal, a.t("common.close"), icons.closeX, false).Key("edit-av-close").OnClick(func() {
					st.avatarOpen.Set(false)
				})
			})

			previewSpec := st.avatarDraft
			if st.avatarTab.Get() == 1 {
				if liveTxt := strings.TrimSpace(st.avatarBadgeText.Get()); liveTxt != "" {
					previewSpec = encodeBotBadgeAvatar(liveTxt, st.avatarBgHex)
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(14), s.Padding(4, 0)).Children(func() {
				a.renderBotAvatar(pal, previewSpec, 56, nil)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(b.Name).Style(s.FontSize(14), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Text(b.Provider).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted))
				})
			})

			a.renderBotAvatarStudio(pal, st, "edit", st.avatarDraft, func(next string) {
				st.avatarDraft = next
				a.bumpBotHostRev(host)
			}, onPickImg)

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				components.SecondaryButton(pal, a.t("common.cancel"), nil).Key("edit-av-cancel").OnClick(func() {
					st.avatarOpen.Set(false)
				})
				components.PrimaryButton(pal, a.t("common.save"), icons.check).Key("edit-av-save").OnClick(func() {
					draft := st.avatarDraft
					if st.avatarTab.Peek() == 1 {
						draft = encodeBotBadgeAvatar(st.avatarBadgeText.Peek(), st.avatarBgHex)
					}
					if onPickImg == nil && strings.HasPrefix(draft, "file:") {
						draft = "penguin"
					}
					host.updateAvatar(b.ID, draft, func() {
						st.avatarOpen.Set(false)
						a.showToast(a.t("bots.avatar.toastUpdated"))
					})
				})
			})
		})
	})
}
