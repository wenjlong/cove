import SwiftUI

/// Tailscale Host connection status, APNs / Live Activity toggles, security guardrails, and appearance.
public struct HostSettingsView: View {
    @Bindable var store: CoveStore
    @Environment(\.covePalette) private var pal
    @Environment(\.coveL10n) private var l10n
    @State private var pendingRevokeDevice: PairedDeviceInfo? = nil
    @State private var confirmDisconnectHost: Bool = false
    @State private var pendingRemoveHost: SavedHost? = nil

    public init(store: CoveStore) {
        self.store = store
    }

    public var body: some View {
        VStack(spacing: 0) {
            HStack(alignment: .bottom) {
                Text(l10n.t("host.title"))
                    .font(.system(size: 28, weight: .bold))
                    .tracking(-0.6)
                    .foregroundStyle(pal.text)

                Spacer()

                Button {
                    store.showQRPairingSheet = true
                } label: {
                    Image(systemName: "qrcode.viewfinder")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(pal.text)
                        .frame(width: 36, height: 36)
                        .background(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(pal.surface)
                                .overlay(
                                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                                        .strokeBorder(pal.border, lineWidth: 1)
                                )
                        )
                }
                .buttonStyle(CovePressButtonStyle(pressedScale: 0.94))
                .accessibilityLabel(l10n.t("host.scanPair"))
            }
            .padding(.horizontal, 18)
            .padding(.top, 10)
            .padding(.bottom, 12)

            ScrollView(showsIndicators: false) {
                VStack(alignment: .leading, spacing: 0) {
                    hostHeroCard

                    if !store.savedHosts.isEmpty {
                        sectionTitle(l10n.t("host.secHosts"))
                        savedHostsCard
                    }

                    if store.isLiveMode && store.hostQuotaSupported {
                        sectionTitle(l10n.t("quota.title"))
                        hostQuotaCard
                    }

                    sectionTitle(l10n.t("host.secPush"))
                    groupedCard {
                        toggleRow(
                            title: l10n.t("host.notifyApprovals"),
                            subtitle: l10n.t("host.notifyApprovalsDesc"),
                            isOn: $store.notifyApprovals
                        )
                        .onChange(of: store.notifyApprovals) { _, enabled in
                            if enabled {
                                Task {
                                    let granted = await store.notifications.requestAuthorization()
                                    if !granted {
                                        store.showToast(
                                            title: l10n.t("toast.notifDeniedTitle"),
                                            subtitle: l10n.t("toast.notifDeniedDesc")
                                        )
                                    }
                                }
                            }
                        }
                        divider
                        toggleRow(
                            title: l10n.t("host.liveActivities"),
                            subtitle: l10n.t("host.liveActivitiesDesc"),
                            isOn: $store.enableLiveActivities
                        )
                        .onChange(of: store.enableLiveActivities) { _, _ in
                            store.syncLiveActivity()
                        }
                        divider
                        Button {
                            Task {
                                await store.triggerPreviewApprovalNotification()
                            }
                        } label: {
                            HStack {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(l10n.t("host.testPush"))
                                        .font(.system(size: 13.5, weight: .medium))
                                        .foregroundStyle(pal.text)
                                    Text(l10n.t("host.testPushDesc"))
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(pal.textMuted)
                                }
                                Spacer()
                                Image(systemName: "bell.badge")
                                    .font(.system(size: 14, weight: .semibold))
                                    .foregroundStyle(pal.textSecondary)
                            }
                            .padding(14)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }

                    if store.isLiveMode && !store.pairedDevices.isEmpty {
                        sectionTitle(l10n.t("host.secDevices"))
                        groupedCard {
                            ForEach(Array(store.pairedDevices.enumerated()), id: \.element.id) { idx, dev in
                                HStack(spacing: 10) {
                                    Image(systemName: "iphone")
                                        .font(.system(size: 15, weight: .medium))
                                        .foregroundStyle(dev.isCurrentDevice ? pal.text : pal.textSecondary)
                                        .frame(width: 24)
                                    VStack(alignment: .leading, spacing: 2) {
                                        HStack(spacing: 6) {
                                            Text(dev.name)
                                                .font(.system(size: 13.5, weight: .medium))
                                                .foregroundStyle(pal.text)
                                                .lineLimit(1)
                                            if dev.isCurrentDevice {
                                                Text(l10n.t("host.thisDevice"))
                                                    .font(.system(size: 10, weight: .semibold))
                                                    .foregroundStyle(pal.success)
                                                    .padding(.horizontal, 6)
                                                    .padding(.vertical, 2)
                                                    .background(Capsule().fill(pal.successBg))
                                            }
                                        }
                                        if !dev.lastSeenText.isEmpty {
                                            Text(l10n.tf("host.lastSeen", ["time": dev.lastSeenText]))
                                                .font(.system(size: 11))
                                                .foregroundStyle(pal.textMuted)
                                        }
                                    }
                                    Spacer(minLength: 6)
                                    if !dev.isCurrentDevice {
                                        Button {
                                            pendingRevokeDevice = dev
                                        } label: {
                                            Text(l10n.t("host.revokeDevice"))
                                                .font(.system(size: 12, weight: .semibold))
                                                .foregroundStyle(pal.danger)
                                                .padding(.horizontal, 10)
                                                .padding(.vertical, 5)
                                                .background(Capsule().fill(pal.dangerBg))
                                        }
                                        .buttonStyle(.plain)
                                    }
                                }
                                .padding(.horizontal, 14)
                                .padding(.vertical, 12)

                                if idx < store.pairedDevices.count - 1 {
                                    divider
                                }
                            }
                        }
                    }

                    sectionTitle(l10n.t("host.secSecurityAppearance"))
                    groupedCard {
                        toggleRow(
                            title: l10n.t("host.faceID"),
                            subtitle: l10n.t("host.faceIDDesc"),
                            isOn: $store.requireFaceIDForApprovals
                        )
                        divider
                        VStack(alignment: .leading, spacing: 9) {
                            Text(l10n.t("host.appearance"))
                                .font(.system(size: 13.5, weight: .medium))
                                .foregroundStyle(pal.text)
                            CoveSegmented(options: AppThemeMode.allCases, selection: $store.themeMode) { $0.localizedTitle(l10n) }
                        }
                        .padding(14)
                        divider
                        languagePickerRow
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 108)
            }
        }
        .background(pal.stage)
        .task(id: store.isLiveMode) {
            if store.isLiveMode {
                await store.refreshDevices()
                await store.refreshHostQuota()
            }
        }
        .alert(
            pendingRevokeDevice.map { l10n.tf("host.revokeConfirmTitle", ["name": $0.name]) } ?? l10n.t("host.revokeDevice"),
            isPresented: Binding(
                get: { pendingRevokeDevice != nil },
                set: { if !$0 { pendingRevokeDevice = nil } }
            )
        ) {
            if let dev = pendingRevokeDevice {
                Button(l10n.t("host.revokeDevice"), role: .destructive) {
                    let id = dev.id
                    pendingRevokeDevice = nil
                    Task { await store.revokeDevice(id: id) }
                }
                Button(l10n.t("common.cancel"), role: .cancel) {
                    pendingRevokeDevice = nil
                }
            }
        }
        .alert(
            l10n.tf("host.disconnectConfirmTitle", ["name": store.host?.name ?? ""]),
            isPresented: $confirmDisconnectHost
        ) {
            Button(l10n.t("common.cancel"), role: .cancel) {}
            Button(l10n.t("host.disconnect"), role: .destructive) {
                store.disconnectHost()
            }
        } message: {
            Text(l10n.t("host.disconnectConfirmDesc"))
        }
        .alert(
            pendingRemoveHost.map { l10n.tf("host.removeHostConfirmTitle", ["name": $0.displayName]) } ?? l10n.t("host.removeHost"),
            isPresented: Binding(
                get: { pendingRemoveHost != nil },
                set: { if !$0 { pendingRemoveHost = nil } }
            )
        ) {
            if let host = pendingRemoveHost {
                Button(l10n.t("host.removeHost"), role: .destructive) {
                    let id = host.id
                    pendingRemoveHost = nil
                    Task { await store.removeHost(id: id) }
                }
                Button(l10n.t("common.cancel"), role: .cancel) {
                    pendingRemoveHost = nil
                }
            }
        } message: {
            Text(pendingRemoveHost?.id == store.activeHostID
                ? l10n.t("host.removeActiveHostConfirmDesc")
                : l10n.t("host.removeHostConfirmDesc"))
        }
    }

    private var hostQuotaCard: some View {
        groupedCard {
            let quotaStatus: String = if store.hostQuotaLoading {
                l10n.t("quota.loading")
            } else if let err = store.hostQuotaError {
                err
            } else if store.hostQuota.isEmpty {
                l10n.t("quota.empty")
            } else {
                l10n.t("quota.title")
            }
            HStack(spacing: 10) {
                Text(quotaStatus)
                .font(.system(size: 12))
                .foregroundStyle(store.hostQuotaError != nil ? pal.danger : pal.textMuted)
                Spacer(minLength: 6)
                Button {
                    Task { await store.refreshHostQuota() }
                } label: {
                    Text(l10n.t("quota.refresh"))
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(Capsule().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
                .disabled(store.hostQuotaLoading)
            }
            .padding(14)

            ForEach(store.hostQuota) { entry in
                divider
                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 8) {
                        Text(entry.label)
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(pal.text)
                        Spacer(minLength: 6)
                        if entry.status == "ok" && !entry.summary.isEmpty {
                            Text(entry.summary)
                                .font(.system(size: 12, design: .monospaced))
                                .foregroundStyle(pal.textSecondary)
                        }
                    }
                    if entry.status != "ok" {
                        let detail = entry.error.isEmpty ? entry.status : entry.error
                        if !detail.isEmpty {
                            Text(detail)
                                .font(.system(size: 11.5))
                                .foregroundStyle(pal.textMuted)
                        }
                    }
                    if !entry.resetText.isEmpty {
                        Text(l10n.tf("quota.reset", ["time": entry.resetText]))
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                    }
                }
                .padding(14)
            }
        }
    }

    private var savedHostsCard: some View {
        groupedCard {
            ForEach(Array(store.savedHosts.enumerated()), id: \.element.id) { idx, saved in
                let isActive = saved.id == store.activeHostID
                HStack(spacing: 10) {
                    Image(systemName: "desktopcomputer")
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(isActive ? pal.text : pal.textSecondary)
                        .frame(width: 24)
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 6) {
                            Text(saved.displayName)
                                .font(.system(size: 13.5, weight: .medium))
                                .foregroundStyle(pal.text)
                                .lineLimit(1)
                            if isActive {
                                Text(l10n.t("host.currentHost"))
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(pal.success)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(Capsule().fill(pal.successBg))
                            }
                        }
                        Text(saved.credentials.baseURL)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                    Spacer(minLength: 6)
                    if !isActive || store.host == nil {
                        Button {
                            Task { await store.switchHost(id: saved.id) }
                        } label: {
                            Text(l10n.t("host.switchTo"))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(pal.text)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(
                                    Capsule()
                                        .fill(pal.surfaceMuted)
                                        .overlay(Capsule().strokeBorder(pal.border, lineWidth: 1))
                                )
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("\(l10n.t("host.switchTo")) \(saved.displayName)")
                    }
                    Button {
                        pendingRemoveHost = saved
                    } label: {
                        Image(systemName: "trash")
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(pal.textSecondary)
                            .frame(width: 30, height: 30)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("\(l10n.t("host.removeHost")) \(saved.displayName)")
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 12)

                if idx < store.savedHosts.count - 1 {
                    divider
                }
            }
            divider
            Button {
                store.showQRPairingSheet = true
            } label: {
                HStack(spacing: 8) {
                    Image(systemName: "plus.circle")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(pal.textSecondary)
                    Text(l10n.t("host.addHost"))
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(pal.text)
                    Spacer()
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(pal.textMuted)
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 12)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        }
    }

    @ViewBuilder
    private var hostHeroCard: some View {
        if let host = store.host {
            VStack(alignment: .leading, spacing: 12) {
                HStack(alignment: .top, spacing: 8) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(host.name)
                            .font(.system(size: 16.5, weight: .bold))
                            .foregroundStyle(pal.text)
                        Text(host.tailscaleHost)
                            .font(.system(size: 11.5, design: .monospaced))
                            .foregroundStyle(pal.textMuted)
                            .lineLimit(1)
                    }
                    Spacer()
                    let conn = store.connectionState
                    let badgeDot: Color = switch conn {
                    case .live: pal.success
                    case .reconnecting: pal.warning
                    case .offline, .disconnected: pal.danger
                    }
                    let badgeText: String = switch conn {
                    case .live: l10n.t("host.statusLive")
                    case .reconnecting: l10n.t("host.statusReconnecting")
                    case .offline, .disconnected: l10n.t("host.statusOffline")
                    }
                    let badgeBg: Color = switch conn {
                    case .live: pal.successBg
                    case .reconnecting: pal.warningBg
                    case .offline, .disconnected: pal.dangerBg
                    }
                    HStack(spacing: 5) {
                        Circle()
                            .fill(badgeDot)
                            .frame(width: 7, height: 7)
                        Text(badgeText)
                            .font(.system(size: 11, weight: .semibold))
                    }
                    .foregroundStyle(badgeDot)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 4)
                    .background(Capsule().fill(badgeBg))
                }

                HStack(spacing: 8) {
                    metricBox(label: l10n.t("host.metricLatency"), value: "\(host.latencyMs)ms", accent: pal.text, mono: true)
                    metricBox(
                        label: l10n.t("host.metricChannel"),
                        value: host.sseConnected ? l10n.t("host.channelOnline") : l10n.t("host.channelReconnecting"),
                        accent: host.sseConnected ? pal.success : pal.warning,
                        mono: false
                    )
                    metricBox(label: "cove serve", value: host.version, accent: pal.text, mono: true)
                }

                // Latency sparkline
                HStack {
                    Text(store.connectionState == .live ? l10n.t("host.sparkLive") : (store.connectionState == .reconnecting ? l10n.t("host.sparkReconnecting") : l10n.t("host.sparkOffline")))
                        .font(.system(size: 11))
                        .foregroundStyle(pal.textMuted)
                    Spacer()
                    Canvas { ctx, size in
                        let pts = host.latencyHistory
                        guard pts.count >= 2 else { return }
                        let minV = (pts.min() ?? 10) - 2
                        let maxV = (pts.max() ?? 24) + 2
                        let span = max(maxV - minV, 1)
                        var path = Path()
                        for (idx, val) in pts.enumerated() {
                            let x = size.width * CGFloat(idx) / CGFloat(pts.count - 1)
                            let y = size.height * (1.0 - CGFloat((val - minV) / span))
                            if idx == 0 { path.move(to: CGPoint(x: x, y: y)) }
                            else { path.addLine(to: CGPoint(x: x, y: y)) }
                        }
                        ctx.stroke(path, with: .color(store.connectionState == .live ? pal.success : (store.connectionState == .reconnecting ? pal.warning : pal.danger)), style: StrokeStyle(lineWidth: 1.8, lineCap: .round, lineJoin: .round))
                    }
                    .frame(width: 106, height: 18)
                }
                .padding(.horizontal, 11)
                .padding(.vertical, 8)
                .background(
                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                        .fill(pal.surfaceMuted)
                        .overlay(
                            RoundedRectangle(cornerRadius: 11, style: .continuous)
                                .strokeBorder(pal.borderSubtle, lineWidth: 1)
                        )
                )

                if store.isConnectedOverPlainHTTP {
                    HStack(spacing: 8) {
                        Image(systemName: "lock.open.fill")
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(pal.warning)
                        Text(l10n.t("security.plainHTTPWarning"))
                            .font(.system(size: 11.5))
                            .foregroundStyle(pal.textSecondary)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 11)
                    .padding(.vertical, 8)
                    .background(
                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                            .fill(pal.warningBg)
                            .overlay(
                                RoundedRectangle(cornerRadius: 11, style: .continuous)
                                    .strokeBorder(pal.warning.opacity(0.28), lineWidth: 1)
                            )
                    )
                }

                if store.requiresRePair {
                    HStack(spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(pal.danger)
                        VStack(alignment: .leading, spacing: 1) {
                            Text(l10n.t("toast.authExpiredTitle"))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(pal.danger)
                            Text(l10n.t("toast.authExpiredDesc"))
                                .font(.system(size: 11))
                                .foregroundStyle(pal.textSecondary)
                        }
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 11)
                    .padding(.vertical, 9)
                    .background(
                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                            .fill(pal.dangerBg)
                            .overlay(
                                RoundedRectangle(cornerRadius: 11, style: .continuous)
                                    .strokeBorder(pal.danger.opacity(0.28), lineWidth: 1)
                            )
                    )
                }

                HStack(spacing: 8) {
                    if store.requiresRePair {
                        CovePrimaryButton(l10n.t("host.scanPair"), systemImage: "qrcode.viewfinder") {
                            store.showQRPairingSheet = true
                        }
                    } else if store.connectionState != .live {
                        CovePrimaryButton(l10n.t("host.reconnectNow")) {
                            Task { await store.reconnectNow() }
                        }
                    } else {
                        CovePrimaryButton(l10n.t("host.switchHost")) {
                            store.showQRPairingSheet = true
                        }
                    }
                    CoveSecondaryButton(l10n.t("host.disconnect")) {
                        confirmDisconnectHost = true
                    }
                }
            }
            .padding(16)
            .background(
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .fill(pal.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                            .strokeBorder(pal.border, lineWidth: 1)
                    )
                    .shadow(color: .black.opacity(pal.isDark ? 0.28 : 0.04), radius: 6, y: 2)
            )
        } else {
            VStack(alignment: .leading, spacing: 12) {
                HStack(spacing: 10) {
                    CoveLogoMark(size: 32)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(l10n.t("host.unpairedTitle"))
                            .font(.system(size: 16, weight: .bold))
                            .foregroundStyle(pal.text)
                        Text(l10n.t("host.unpairedDesc"))
                            .font(.system(size: 12))
                            .foregroundStyle(pal.textSecondary)
                    }
                }
                CovePrimaryButton(l10n.t("inbox.connectCTA"), systemImage: "qrcode.viewfinder") {
                    store.showQRPairingSheet = true
                }
            }
            .padding(16)
            .background(
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .fill(pal.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                            .strokeBorder(pal.border, lineWidth: 1)
                    )
                    .shadow(color: .black.opacity(pal.isDark ? 0.28 : 0.04), radius: 6, y: 2)
            )
        }
    }

    private func metricBox(label: String, value: String, accent: Color, mono: Bool) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label)
                .font(.system(size: 10.5))
                .foregroundStyle(pal.textMuted)
            Text(value)
                .font(mono ? .system(size: 13.5, weight: .bold, design: .monospaced) : .system(size: 13.5, weight: .bold))
                .foregroundStyle(accent)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 10)
        .padding(.vertical, 9)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(pal.surfaceMuted)
                .overlay(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .strokeBorder(pal.borderSubtle, lineWidth: 1)
                )
        )
    }

    private func sectionTitle(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(pal.textMuted)
            .padding(.horizontal, 4)
            .padding(.top, 16)
            .padding(.bottom, 8)
    }

    private func groupedCard<Content: View>(@ViewBuilder content: () -> Content) -> some View {
        VStack(spacing: 0, content: content)
            .background(
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .fill(pal.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                            .strokeBorder(pal.border, lineWidth: 1)
                    )
                    .shadow(color: .black.opacity(pal.isDark ? 0.25 : 0.04), radius: 5, y: 2)
            )
    }

    private func toggleRow(title: String, subtitle: String, isOn: Binding<Bool>) -> some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(pal.text)
                Text(subtitle)
                    .font(.system(size: 11.5))
                    .foregroundStyle(pal.textMuted)
            }
            Spacer()
            CoveSwitch(isOn: isOn)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
    }

    private var languagePickerRow: some View {
        let currentLabel: String = {
            if store.language == .system {
                return l10n.tf("host.langSystem", ["lang": l10n.locale.nativeName])
            }
            return store.language.nativeName
        }()

        return HStack(spacing: 12) {
            Text(l10n.t("host.language"))
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(pal.text)
            Spacer()
            Menu {
                Button {
                    withAnimation(CoveMotion.fast) {
                        store.language = .system
                    }
                } label: {
                    let sysTitle = l10n.tf("host.langSystem", ["lang": CoveL10n.resolveLocale(override: .system).nativeName])
                    if store.language == .system {
                        Label(sysTitle, systemImage: "checkmark")
                    } else {
                        Text(sysTitle)
                    }
                }
                Divider()
                ForEach(AppLanguage.bundledLocales) { lang in
                    Button {
                        withAnimation(CoveMotion.fast) {
                            store.language = lang
                        }
                    } label: {
                        if store.language == lang {
                            Label(lang.nativeName, systemImage: "checkmark")
                        } else {
                            Text(lang.nativeName)
                        }
                    }
                }
            } label: {
                HStack(spacing: 5) {
                    Text(currentLabel)
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(pal.textSecondary)
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(pal.textMuted)
                }
                .padding(.horizontal, 10)
                .frame(height: 30)
                .background(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(pal.surfaceMuted)
                        .overlay(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .strokeBorder(pal.borderSubtle, lineWidth: 1)
                        )
                )
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 12)
    }

    private var divider: some View {
        Rectangle()
            .fill(pal.borderSubtle)
            .frame(height: 1)
            .padding(.horizontal, 14)
    }
}
