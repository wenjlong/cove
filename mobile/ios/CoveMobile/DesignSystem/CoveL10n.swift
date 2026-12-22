import Foundation
import SwiftUI

/// Supported iOS app languages aligned 1:1 with Desktop Cove's 8 bundled locales.
public enum AppLanguage: String, CaseIterable, Identifiable, Codable, Sendable {
    case system
    case en
    case zhHans = "zh-Hans"
    case zhHant = "zh-Hant"
    case ja
    case ko
    case es
    case fr
    case de

    public var id: String { rawValue }

    /// All concrete bundled locale codes (excluding `.system`).
    public static var bundledLocales: [AppLanguage] {
        [.en, .zhHans, .zhHant, .ja, .ko, .es, .fr, .de]
    }

    public var nativeName: String {
        switch self {
        case .system: "System"
        case .en: "English"
        case .zhHans: "简体中文"
        case .zhHant: "繁體中文"
        case .ja: "日本語"
        case .ko: "한국어"
        case .es: "Español"
        case .fr: "Français"
        case .de: "Deutsch"
        }
    }
}

/// Lightweight bundled catalog translator with zero restart required when switching languages.
public struct CoveL10n: Equatable, Sendable {
    private static let languageDefaultsKey = "cove.mobile.language"

    public let locale: AppLanguage
    private let table: [String: String]
    private let fallback: [String: String]

    /// Resolves the active `CoveL10n` from `UserDefaults.standard` (matching `CoveStore.language`),
    /// safe to call from nonisolated contexts such as `LocalizedError` or DTO mappers.
    public static var current: CoveL10n {
        let raw = UserDefaults.standard.string(forKey: languageDefaultsKey)
        let override = raw.flatMap(AppLanguage.init(rawValue:)) ?? .system
        return CoveL10n(language: override)
    }

    public init(language: AppLanguage, preferredLanguages: [String] = Locale.preferredLanguages) {
        let resolved = Self.resolveLocale(override: language, preferredLanguages: preferredLanguages)
        self.locale = resolved
        self.fallback = Self.loadCatalog(for: .en)
        self.table = (resolved == .en) ? self.fallback : Self.loadCatalog(for: resolved)
    }

    public func t(_ key: String) -> String {
        table[key] ?? fallback[key] ?? key
    }

    public func tf(_ key: String, _ args: [String: String]) -> String {
        var result = t(key)
        for (k, v) in args {
            result = result.replacingOccurrences(of: "{\(k)}", with: v)
        }
        return result
    }

    /// Normalizes a user override or BCP 47 `Locale.preferredLanguages` list to one of the 8 bundled locales.
    public static func resolveLocale(
        override: AppLanguage,
        preferredLanguages: [String] = Locale.preferredLanguages
    ) -> AppLanguage {
        if override != .system {
            return override
        }
        for raw in preferredLanguages {
            if let matched = normalizeTag(raw) {
                return matched
            }
        }
        return .en
    }

    public static func normalizeTag(_ raw: String) -> AppLanguage? {
        let tag = raw.lowercased().replacingOccurrences(of: "_", with: "-")
        if tag.hasPrefix("zh-hant") || tag.hasPrefix("zh-tw") || tag.hasPrefix("zh-hk") || tag.hasPrefix("zh-mo") {
            return .zhHant
        }
        if tag.hasPrefix("zh") {
            return .zhHans
        }
        if tag.hasPrefix("ja") { return .ja }
        if tag.hasPrefix("ko") { return .ko }
        if tag.hasPrefix("es") { return .es }
        if tag.hasPrefix("fr") { return .fr }
        if tag.hasPrefix("de") { return .de }
        if tag.hasPrefix("en") { return .en }
        return nil
    }

    public static func loadCatalog(for locale: AppLanguage) -> [String: String] {
        let resolved = (locale == .system) ? AppLanguage.en : locale
        return CatalogCache.shared.catalog(for: resolved) {
            let resourceName = "cove-locale-\(resolved.rawValue)"
            let bundles = [Bundle.main, Bundle(for: BundleFinder.self)]
            for bundle in bundles {
                if let url = bundle.url(forResource: resourceName, withExtension: "json"),
                   let data = try? Data(contentsOf: url),
                   let dict = try? JSONDecoder().decode([String: String].self, from: data) {
                    return dict
                }
            }
            return [:]
        }
    }
}

private final class CatalogCache: @unchecked Sendable {
    static let shared = CatalogCache()
    private let lock = NSLock()
    private var cache: [AppLanguage: [String: String]] = [:]

    func catalog(for locale: AppLanguage, loader: () -> [String: String]) -> [String: String] {
        lock.lock()
        if let existing = cache[locale] {
            lock.unlock()
            return existing
        }
        lock.unlock()
        let loaded = loader()
        if !loaded.isEmpty {
            lock.lock()
            cache[locale] = loaded
            lock.unlock()
        }
        return loaded
    }
}

private final class BundleFinder {}

private struct CoveL10nEnvironmentKey: EnvironmentKey {
    static let defaultValue = CoveL10n(language: .system)
}

public extension EnvironmentValues {
    var coveL10n: CoveL10n {
        get { self[CoveL10nEnvironmentKey.self] }
        set { self[CoveL10nEnvironmentKey.self] = newValue }
    }
}
