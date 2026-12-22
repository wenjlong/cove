package config

import "reflect"

// Presentation holds the desktop-owned preference fields persisted by the
// Workspace Engine. Repositories and thread metadata/messages are owned by the
// Engine itself; UI hosts update these presentation fields through the Engine's
// mutation path so every save is serialized by the single writer.
//
// WorktreeRoot, RunSetupScript, EnabledAgents, and DefaultModels are host-owned
// settings (see HostSettingsUpdate). They remain on Presentation for snapshot
// compatibility, but ApplyTo intentionally leaves them untouched so async
// desktop saves cannot clobber remote UpdateHostSettings changes.
type Presentation struct {
	Onboarded                   bool
	Locale                      string
	HistoryChecked              map[string]bool
	EnabledAgents               []string
	QuotaAgents                 []string
	LastProvider                string
	DefaultModels               map[string]string
	DefaultEfforts              map[string]string
	DefaultModes                map[string]string
	LastBaseBranches            map[string]string
	ChatLayout                  *SavedPane
	Sidebar                     SavedSidebar
	WorkspaceName               string
	ExternalEditor              int
	ThemeMode                   int
	CompactDensity              bool
	DiffLayout                  int
	FontSize                    int
	UIFont                      string
	MonoFont                    string
	WorktreeRoot                string
	BaseBranch                  string
	RunSetupScript              bool
	TmuxPersist                 bool
	NotifyApproval              bool
	NotifyComplete              bool
	HookPort                    string
	HideHookOutput              bool
	DisableAutoUpdate           bool
	SkippedVersion              string
	BackgroundRuns              *bool
	PreventSleep                bool
	MobileSyncEnabled           *bool
	MobileSyncNetwork           string
	CustomSyncURL               string
	RelayEnabled                bool
	RelayURL                    string
	RelayHostID                 string
	ExternalSyncOnStartup       bool
	ExternalSyncSkipOrcaFolders bool
	ExternalSyncIncludeArchived bool
	ExternalSyncOrcaPath        string
	ExternalSyncT3CodePath      string
	BotsResidentEnabled         *bool
	BotsMobilePushNeedsYou      *bool
	BotsDefaultPermission       string
	BotsAutoScanOrca            bool
}

// hostOwnedPresentationFields are updated through UpdateHostSettings instead of
// the presentation mutation path.
var hostOwnedPresentationFields = map[string]struct{}{
	"WorktreeRoot":   {},
	"RunSetupScript": {},
	"EnabledAgents":  {},
	"DefaultModels":  {},
}

// PresentationFromPreferences captures every non-repo/thread field from p.
func PresentationFromPreferences(p Preferences) Presentation {
	var out Presentation
	copySameNamedFields(reflect.ValueOf(&out).Elem(), reflect.ValueOf(p), nil)
	return out
}

// ApplyTo copies the presentation-owned fields onto dst without touching
// Repos/Threads or host-owned settings. Maps, slices, pointers, and layout
// trees are cloned so the Engine never shares mutable UI state.
func (p Presentation) ApplyTo(dst *Preferences) {
	if dst == nil {
		return
	}
	copySameNamedFields(reflect.ValueOf(dst).Elem(), reflect.ValueOf(p), hostOwnedPresentationFields)
}

// copySameNamedFields copies exported fields with matching names and types from
// src to dst, cloning reference values so callers never share mutable state.
// Keeping this reflective avoids maintaining three parallel field lists.
func copySameNamedFields(dst, src reflect.Value, skip map[string]struct{}) {
	if !dst.IsValid() || !src.IsValid() || dst.Kind() != reflect.Struct || src.Kind() != reflect.Struct {
		return
	}
	srcType := src.Type()
	srcFields := make(map[string]reflect.Value, srcType.NumField())
	for i := 0; i < srcType.NumField(); i++ {
		field := srcType.Field(i)
		if !field.IsExported() {
			continue
		}
		srcFields[field.Name] = src.Field(i)
	}
	dstType := dst.Type()
	for i := 0; i < dstType.NumField(); i++ {
		field := dstType.Field(i)
		if !field.IsExported() {
			continue
		}
		if skip != nil {
			if _, ok := skip[field.Name]; ok {
				continue
			}
		}
		srcField, ok := srcFields[field.Name]
		if !ok || srcField.Type() != field.Type {
			continue
		}
		dstField := dst.Field(i)
		if !dstField.CanSet() {
			continue
		}
		dstField.Set(clonePresentationValue(srcField))
	}
}

func clonePresentationValue(v reflect.Value) reflect.Value {
	if !v.IsValid() {
		return v
	}
	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(clonePresentationValue(iter.Key()), clonePresentationValue(iter.Value()))
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(clonePresentationValue(v.Index(i)))
		}
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(clonePresentationValue(v.Elem()))
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			if !field.IsExported() || !out.Field(i).CanSet() {
				continue
			}
			out.Field(i).Set(clonePresentationValue(v.Field(i)))
		}
		return out
	default:
		return v
	}
}
