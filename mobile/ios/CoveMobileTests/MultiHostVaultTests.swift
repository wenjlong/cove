import Foundation
import Testing
@testable import CoveMobile

@MainActor
private final class InMemoryHostVault: CoveHostVaultStoring {
    var hosts: [SavedHost]
    var active: String?

    init(hosts: [SavedHost], active: String? = nil) {
        self.hosts = hosts
        self.active = active
    }

    func loadActiveHost() -> PairedHostCredentials? {
        guard let id = active else { return nil }
        return hosts.first(where: { $0.id == id })?.credentials
    }
    func loadHosts() -> [SavedHost] { hosts }
    func activeHostID() -> String? { active }
    func saveHost(_ credentials: PairedHostCredentials) -> SavedHost {
        let id = HostVaultState.hostKey(for: credentials.baseURL)
        let host = SavedHost(id: id, credentials: credentials)
        if let idx = hosts.firstIndex(where: { $0.id == id }) {
            hosts[idx] = host
        } else {
            hosts.append(host)
        }
        active = id
        return host
    }
    func activateHost(id: String) -> SavedHost? {
        guard let host = hosts.first(where: { $0.id == id }) else { return nil }
        active = id
        return host
    }
    func removeHost(id: String) {
        hosts.removeAll { $0.id == id }
        if active == id { active = nil }
    }
    func credentials(matchingBaseURL baseURL: String) -> PairedHostCredentials? {
        let key = HostVaultState.hostKey(for: baseURL)
        return hosts.first(where: { $0.id == key })?.credentials
    }
}

private struct MultiHostPassAuth: CoveBiometricAuthenticator {
    func authenticate(reason: String) async -> Bool { true }
}

/// Stub backend for the "current" host before switching.
private final class MultiHostStubBackend: CoveBackendClient, @unchecked Sendable {
    var snapshot: WorkspaceSnapshot
    var terminals: [RemoteTerminalInfo] = [
        RemoteTerminalInfo(id: "term-1", threadID: "t1", kind: "shell", cwd: "/synthetic", cols: 80, rows: 24, running: true)
    ]

    init(snapshot: WorkspaceSnapshot) {
        self.snapshot = snapshot
    }

    func fetchSnapshot(refreshDiffs: Bool) async throws -> WorkspaceSnapshot { snapshot }
    func listDirectory(path: String) async throws -> HostDirListing {
        HostDirListing(currentPath: path, parentPath: nil, isGitRepo: false, entries: [])
    }
    func registerRepo(path: String) async throws -> HostRepo {
        HostRepo(id: "r", name: "r", path: path, baseBranch: "main", branches: ["main"])
    }
    func answerQuestion(threadID: String, questionID: String, answers: [AgentQuestionAnswer]?) async throws {}
    func resolveApproval(id: String, decision: ApprovalDecision) async throws {}
    func sendMessage(threadID: String, text: String, chips: [ComposerChip], mode: PermissionMode) async throws -> String { "" }
    func createThread(draft: NewTaskDraft) async throws -> AgentThread { snapshot.threads[0] }
    func updateThreadModel(threadID: String, modelID: String, modelLabel: String, effort: String) async throws -> AgentThread {
        snapshot.threads[0]
    }
    func deleteThread(threadID: String, removeWorktree: Bool, discardIgnored: Bool) async throws {}
    func pairHost(qrPayload: String) async throws -> HostProfile { snapshot.host }
    func fetchBotsSnapshot() async throws -> BotsSnapshot {
        BotsSnapshot(
            bots: [],
            groups: [],
            goals: [:],
            modes: [:],
            connectorStatus: [:],
            activeRuns: [],
            repos: [],
            eventSeq: 0
        )
    }
    func listTerminals(threadID: String?) async throws -> [RemoteTerminalInfo] { terminals }
}

private final class MockMultiHostURLProtocol: URLProtocol, @unchecked Sendable {
    nonisolated(unsafe) static var handler: ((URLRequest) throws -> (Int, Data))?

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let handler = Self.handler else {
            client?.urlProtocol(self, didFailWithError: URLError(.badURL))
            return
        }
        do {
            let (status, data) = try handler(request)
            let resp = HTTPURLResponse(
                url: request.url!,
                statusCode: status,
                httpVersion: nil,
                headerFields: ["Content-Type": "application/json"]
            )!
            client?.urlProtocol(self, didReceive: resp, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}
}

@MainActor
@Suite(.serialized)
struct MultiHostVaultTests {
    // MARK: - Pure migration & vault model

    @Test func migratesLegacyPrimaryHostWithoutLosingCredentialsOrPairingIdentity() throws {
        let legacy = PairedHostCredentials(
            baseURL: "http://192.168.1.8:8420",
            token: "legacy-token",
            deviceID: "dev-legacy",
            hostName: "Studio Mac"
        )
        let legacyData = try JSONEncoder().encode(legacy)
        let clientID = Data("pairing-client-identity".utf8)
        let before: [String: Data] = [
            HostVaultState.legacyPrimaryAccount: legacyData,
            HostVaultState.pairingClientAccount: clientID
        ]

        let migration = HostVaultState.migrateAccounts(before)
        #expect(migration.changed)
        #expect(migration.state.hosts.count == 1)
        #expect(migration.state.activeHostID == "http://192.168.1.8:8420")
        #expect(migration.state.activeHost?.credentials == legacy)
        #expect(migration.state.hosts.first?.id == "http://192.168.1.8:8420")
        // Legacy account is retired; new accounts carry the host list + active ID.
        #expect(migration.accounts[HostVaultState.legacyPrimaryAccount] == nil)
        #expect(migration.accounts[HostVaultState.savedHostsAccount] != nil)
        #expect(migration.accounts[HostVaultState.activeHostAccount] == Data("http://192.168.1.8:8420".utf8))
        // Pairing identity is preserved byte-for-byte.
        #expect(migration.accounts[HostVaultState.pairingClientAccount] == clientID)

        // Second load is idempotent and keeps the pairing identity intact.
        let second = HostVaultState.migrateAccounts(migration.accounts)
        #expect(!second.changed)
        #expect(second.state == migration.state)
        #expect(second.accounts[HostVaultState.pairingClientAccount] == clientID)
    }

    @Test func migratesWhenLegacyIsEmptyOrCorrupt() {
        let corrupt = HostVaultState.migrateAccounts([
            HostVaultState.legacyPrimaryAccount: Data("not-json".utf8),
            HostVaultState.pairingClientAccount: Data("id-1".utf8)
        ])
        #expect(corrupt.state.hosts.isEmpty)
        #expect(corrupt.state.activeHostID == nil)
        #expect(corrupt.accounts[HostVaultState.legacyPrimaryAccount] == nil)
        #expect(corrupt.accounts[HostVaultState.pairingClientAccount] == Data("id-1".utf8))
    }

    @Test func savedHostListSwitchesActiveAndRemovesWithoutWipingOthers() throws {
        let hostA = PairedHostCredentials(baseURL: "http://10.0.0.2:8420/", token: "a", deviceID: "da", hostName: "A")
        let hostB = PairedHostCredentials(baseURL: "http://10.0.0.3:8420", token: "b", deviceID: "db", hostName: "B")
        let hostC = PairedHostCredentials(baseURL: "http://10.0.0.4:8420", token: "c", deviceID: "dc", hostName: "C")

        var state = HostVaultState()
        let savedA = state.upsert(hostA)
        let savedB = state.upsert(hostB)
        let savedC = state.upsert(hostC)
        #expect(savedA.id == "http://10.0.0.2:8420")
        #expect(state.hosts.count == 3)
        #expect(state.activeHostID == savedC.id)

        // Re-saving the same host updates credentials in place instead of duplicating.
        var rotated = hostA
        rotated.token = "a-rotated"
        _ = state.upsert(rotated)
        #expect(state.hosts.count == 3)
        #expect(state.activeHostID == savedA.id)
        #expect(state.activeHost?.credentials.token == "a-rotated")

        // Switching only changes the active pointer.
        let activatedB = state.activate(id: savedB.id)
        #expect(activatedB?.credentials.token == "b")
        #expect(state.activeHostID == savedB.id)
        let activatedMissing = state.activate(id: "missing")
        #expect(activatedMissing == nil)
        #expect(state.activeHostID == savedB.id)

        // Removing the active host leaves other saved credentials untouched and clears active.
        let removedActive = state.remove(id: savedB.id)
        #expect(removedActive)
        #expect(state.hosts.map(\.id) == [savedA.id, savedC.id])
        #expect(state.activeHostID == nil)
        #expect(state.activeHost == nil)
        let removedAgain = state.remove(id: savedB.id)
        #expect(!removedAgain)

        // Round-trip through the persisted account format.
        let encoded = try #require(HostVaultState.encodeHosts(state.hosts))
        let accounts: [String: Data] = [
            HostVaultState.savedHostsAccount: encoded,
            HostVaultState.activeHostAccount: Data(savedC.id.utf8),
            HostVaultState.pairingClientAccount: Data("keep-me".utf8)
        ]
        let result = HostVaultState.migrateAccounts(accounts)
        #expect(!result.changed)
        #expect(result.state.hosts.map(\.id) == [savedA.id, savedC.id])
        #expect(result.state.activeHostID == savedC.id)
        #expect(result.accounts[HostVaultState.pairingClientAccount] == Data("keep-me".utf8))
    }

    @Test func savedHostsWithoutActiveIDStayInactiveAfterReload() throws {
        let hostA = SavedHost(credentials: PairedHostCredentials(
            baseURL: "http://10.0.0.2:8420", token: "a", deviceID: "da", hostName: "A"
        ))
        let hostB = SavedHost(credentials: PairedHostCredentials(
            baseURL: "http://10.0.0.3:8420", token: "b", deviceID: "db", hostName: "B"
        ))
        let encoded = try #require(HostVaultState.encodeHosts([hostA, hostB]))
        // Disconnecting the active host clears active-host-id while keeping other saved hosts.
        let accounts: [String: Data] = [
            HostVaultState.savedHostsAccount: encoded,
            HostVaultState.pairingClientAccount: Data("pairing-id".utf8)
        ]
        let migration = HostVaultState.migrateAccounts(accounts)
        #expect(!migration.changed)
        #expect(migration.state.hosts.map(\.id) == [hostA.id, hostB.id])
        #expect(migration.state.activeHostID == nil)
        #expect(migration.state.activeHost == nil)
        #expect(migration.accounts[HostVaultState.activeHostAccount] == nil)

        // A stale active ID is discarded rather than silently selecting a different host.
        var stale = accounts
        stale[HostVaultState.activeHostAccount] = Data("http://gone.invalid:8420".utf8)
        let staleResult = HostVaultState.migrateAccounts(stale)
        #expect(staleResult.changed)
        #expect(staleResult.state.activeHostID == nil)
        #expect(staleResult.accounts[HostVaultState.activeHostAccount] == nil)
    }

    // MARK: - Store switching / removal / disconnect

    private func makeStubSnapshot() -> WorkspaceSnapshot {
        let diff = DiffFile(
            id: "d1", name: "a.swift", path: "Sources/a.swift", changeKind: "M",
            added: 1, deleted: 0, hunkHeader: "@@ -1 +1 @@",
            lines: [DiffLine(kind: .addition, lineNumber: 1, text: "let a = 1")]
        )
        let thread = AgentThread(
            id: "t1", title: "Host A thread", snippet: "ready", repoName: "demo",
            branch: "main", baseBranch: "main", provider: .claude, model: "Claude",
            status: .ready, timeLabel: "now", added: 1, deleted: 0, prNumber: nil,
            messages: [ChatTurn(id: "m1", role: .assistant, text: "Hi")], diffs: [diff]
        )
        return WorkspaceSnapshot(
            host: HostProfile(
                id: "host-a", name: "Host A", tailscaleHost: "http://127.0.0.1:8420",
                latencyMs: 5, isOnline: true, sseConnected: true, version: "v1.0.0",
                latencyHistory: [5], capabilities: ["files", "review_notes", "terminals"]
            ),
            repos: [HostRepo(id: "r1", name: "demo", path: "/synthetic/demo", baseBranch: "main", branches: ["main"])],
            agents: [],
            threads: [thread],
            approvals: []
        )
    }

    @Test func switchHostResetsTransientStateAndActivatesTargetHost() async throws {
        let credsA = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok-a", deviceID: "dev-a", hostName: "Host A")
        let credsB = PairedHostCredentials(baseURL: "http://127.0.0.1:8421", token: "tok-b", deviceID: "dev-b", hostName: "Host B")
        let hostA = SavedHost(credentials: credsA)
        let hostB = SavedHost(credentials: credsB)
        let vault = InMemoryHostVault(hosts: [hostA, hostB], active: hostA.id)
        let stub = MultiHostStubBackend(snapshot: makeStubSnapshot())
        let suiteName = "cove.multihost.switch.\(UUID().uuidString)"
        let defaults = try #require(UserDefaults(suiteName: suiteName))
        defer { defaults.removePersistentDomain(forName: suiteName) }

        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockMultiHostURLProtocol.self]
        let session = URLSession(configuration: config)
        defer { session.invalidateAndCancel() }
        MockMultiHostURLProtocol.handler = { request in
            let path = request.url?.path ?? ""
            switch path {
            case "/api/v1/snapshot":
                let json = """
                {"host":{"id":"host-b","name":"Host B","tailscale_host":"http://127.0.0.1:8421","version":"v0.6.0","online":true,"capabilities":["files","review_notes","terminals"]},"repos":[],"agents":[],"threads":[],"approvals":[],"event_seq":9}
                """
                return (200, Data(json.utf8))
            case "/api/v1/bots/snapshot":
                return (200, Data(#"{"bots":[],"groups":[],"event_seq":2}"#.utf8))
            case "/api/v1/devices":
                return (200, Data(#"{"devices":[]}"#.utf8))
            default:
                return (500, Data(#"{"error":"synthetic"}"#.utf8))
            }
        }
        defer { MockMultiHostURLProtocol.handler = nil }

        let store = CoveStore(
            client: stub,
            authenticator: MultiHostPassAuth(),
            defaults: defaults,
            hostVault: vault,
            hostClientFactory: { creds in
                try LiveCoveServeClient(credentials: creds, session: session, sseSession: session)
            }
        )
        defer { store.disconnectHost() }
        await store.refreshSnapshot(silent: true)
        await store.refreshBotsSnapshot(silent: true)
        await store.loadTerminals(threadID: nil)
        #expect(store.savedHosts.map(\.id) == [hostA.id, hostB.id])
        #expect(store.activeHostID == hostA.id)
        #expect(store.threads.count == 1)
        #expect(store.terminals.count == 1)

        // Dirty transient state that must not leak across hosts.
        store.setComposerText("draft A", for: "t1")
        store.addChip(label: "pkg/a.go", kind: .file, for: "t1")
        store.setBotChatDraft("bot draft", botID: "b1", chatID: "c1")
        store.setBotGroupDraft("group draft", groupID: "g1")
        store.setBotWorkerDraft("worker draft", botID: "b1", workerID: "w1")
        store.selectedDiffFileIDByThread["t1"] = "d1"
        store.navigationPath = ["t1"]
        store.pendingDeepLink = URL(string: "cove://thread/t1")

        await store.switchHost(id: hostB.id)

        #expect(store.activeHostID == hostB.id)
        #expect(vault.activeHostID() == hostB.id)
        #expect(store.savedHosts.count == 2)
        #expect(store.host?.name == "Host B")
        #expect(store.isLiveMode)
        #expect(store.liveClient != nil)
        #expect(store.threads.isEmpty)
        #expect(store.terminals.isEmpty)
        #expect(store.activeTerminalID == nil)
        #expect(store.composerText(for: "t1").isEmpty)
        #expect(store.composerChips(for: "t1").isEmpty)
        #expect(store.botChatDraft(botID: "b1", chatID: "c1").isEmpty)
        #expect(store.botGroupDraft(groupID: "g1").isEmpty)
        #expect(store.botWorkerDraft(botID: "b1", workerID: "w1").isEmpty)
        #expect(store.selectedDiffFileIDByThread.isEmpty)
        #expect(store.navigationPath.isEmpty)
        #expect(store.pendingDeepLink == nil)
        #expect(store.toast?.title == store.l10n.t("host.toastSwitchedTitle"))
        #expect(store.toast?.subtitle.contains("Host B") == true)
    }

    @Test func disconnectRemovesOnlyActiveHostAndKeepsOtherSavedHosts() async throws {
        let credsA = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok-a", deviceID: "dev-a", hostName: "Host A")
        let credsB = PairedHostCredentials(baseURL: "http://127.0.0.1:8421", token: "tok-b", deviceID: "dev-b", hostName: "Host B")
        let hostA = SavedHost(credentials: credsA)
        let hostB = SavedHost(credentials: credsB)
        let vault = InMemoryHostVault(hosts: [hostA, hostB], active: hostB.id)
        let stub = MultiHostStubBackend(snapshot: makeStubSnapshot())
        let defaults = try #require(UserDefaults(suiteName: "cove.multihost.disconnect.\(UUID().uuidString)"))
        let store = CoveStore(client: stub, authenticator: MultiHostPassAuth(), defaults: defaults, hostVault: vault)
        await store.refreshSnapshot(silent: true)
        store.setComposerText("draft", for: "t1")
        store.setBotChatDraft("bot draft", botID: "b1", chatID: "c1")

        store.disconnectHost()

        #expect(store.savedHosts.map(\.id) == [hostA.id])
        #expect(store.activeHostID == nil)
        #expect(vault.hosts.map(\.id) == [hostA.id])
        #expect(vault.activeHostID() == nil)
        #expect(vault.loadActiveHost() == nil)
        #expect(vault.hosts.first?.credentials == credsA)
        #expect(store.host == nil)
        #expect(store.client == nil)
        #expect(!store.isLiveMode)
        #expect(store.threads.isEmpty)
        #expect(store.composerText(for: "t1").isEmpty)
        #expect(store.toast?.title == store.l10n.t("toast.disconnectedTitle"))
    }

    @Test func disconnectOnSingleHostLeavesVaultEmpty() async throws {
        let creds = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok", deviceID: "dev", hostName: "Only")
        let host = SavedHost(credentials: creds)
        let vault = InMemoryHostVault(hosts: [host], active: host.id)
        let stub = MultiHostStubBackend(snapshot: makeStubSnapshot())
        let defaults = try #require(UserDefaults(suiteName: "cove.multihost.single.\(UUID().uuidString)"))
        let store = CoveStore(client: stub, authenticator: MultiHostPassAuth(), defaults: defaults, hostVault: vault)
        await store.refreshSnapshot(silent: true)

        store.disconnectHost()

        #expect(vault.hosts.isEmpty)
        #expect(vault.activeHostID() == nil)
        #expect(store.savedHosts.isEmpty)
        #expect(store.activeHostID == nil)
    }

    @Test func removeHostDeletesOnlyNonActiveHost() async throws {
        let credsA = PairedHostCredentials(baseURL: "http://127.0.0.1:8420", token: "tok-a", deviceID: "dev-a", hostName: "Host A")
        let credsB = PairedHostCredentials(baseURL: "http://127.0.0.1:8421", token: "tok-b", deviceID: "dev-b", hostName: "Host B")
        let hostA = SavedHost(credentials: credsA)
        let hostB = SavedHost(credentials: credsB)
        let vault = InMemoryHostVault(hosts: [hostA, hostB], active: hostA.id)
        let stub = MultiHostStubBackend(snapshot: makeStubSnapshot())
        let defaults = try #require(UserDefaults(suiteName: "cove.multihost.remove.\(UUID().uuidString)"))
        let store = CoveStore(client: stub, authenticator: MultiHostPassAuth(), defaults: defaults, hostVault: vault)
        await store.refreshSnapshot(silent: true)

        await store.removeHost(id: hostB.id)

        #expect(store.savedHosts.map(\.id) == [hostA.id])
        #expect(store.activeHostID == hostA.id)
        #expect(vault.activeHostID() == hostA.id)
        #expect(vault.loadActiveHost() == credsA)
        #expect(store.client != nil)
        #expect(store.toast?.title == store.l10n.t("host.toastHostRemovedTitle"))
    }
}
