package handler

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ragequitninja/unrest/internal/api"
	"github.com/ragequitninja/unrest/internal/apps"
	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/dest"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/health"
	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restore"
	"github.com/ragequitninja/unrest/internal/runner"
	"github.com/ragequitninja/unrest/internal/settings"
)

// types are the Go types of the contract's object schemas.
var types = map[string]any{
	"Status": health.Status{}, "StateChanged": health.Status{}, "NextJob": health.NextJob{}, "Attention": health.Attention{},
	"Subject": health.Subject{}, "DestinationSpace": health.Space{}, "DataFolder": health.DataFolder{}, "Array": array.Status{},

	"Settings": settings.Settings{}, "SettingsChanged": settings.Settings{},

	"DestinationInput": dest.Input{}, "DiskDetails": dest.DiskDetails{}, "S3Details": dest.S3Details{}, "SSHDetails": dest.SSHDetails{},
	"NewDestination": dest.NewInput{}, "DestinationCreated": dest.Created{}, "HeldBackup": dest.HeldBackup{}, "HeldSource": dest.HeldSource{}, "DestinationTest": dest.TestInput{},
	"Trust": dest.Trust{}, "Destination": dest.Destination{}, "Check": dest.Check{}, "RecoverySheet": dest.Sheet{},

	"Schedule": jobs.Schedule{}, "KeepRule": jobs.Keep{}, "BackupInput": jobs.BackupInput{}, "BackupAppInput": jobs.App{},
	"Backup": jobs.BackupView{}, "BackupFolder": jobs.Folder{}, "CopyInput": jobs.CopyInput{}, "CopyWhen": jobs.When{}, "Copy": jobs.CopyView{},

	"Docker": apps.Docker{}, "AppList": apps.List{}, "App": apps.App{}, "AppPart": apps.Part{}, "AppMount": apps.Mount{},
	"Places": folders.Places{}, "Place": folders.Place{}, "FolderList": folders.List{}, "Folder": folders.Folder{},

	"Run": runner.Run{}, "RunChanged": runner.Run{}, "RunStep": runner.Step{}, "RunProgress": runner.Progress{}, "RestoreInfo": runner.RestoreInfo{},
	"RunDetails": runner.Details{}, "UnreadableFile": runner.UnreadableFile{}, "DamagedFile": runner.DamagedFile{}, "LogLine": runner.LogLine{},
	"ActivityPage": runner.Page{},

	"RestoreSource": restore.Source{}, "Holder": restore.Holder{}, "Snapshot": restore.Date{}, "SnapshotFolder": restore.Folder{},
	"SnapshotEntry": restore.Entry{}, "SearchHit": restore.Hit{}, "FilesRestore": restore.FilesInput{}, "AppRestore": restore.AppInput{},
	"SettingsRestore": restore.SettingsInput{}, "SettingsPart": restore.Part{},
}

// skip are object schemas without a Go type of their own: the handler's
// small answers, bodies read as generated, operations' results, and events'
// payloads, which repotest checks as they are published.
var skip = []string{
	"DestinationList", "OpenedDestination", "DataFolderInput", "SettingsPartList", "SettingsSize", "MeasureRequest", "Measurement", "SSHKey", "RecoveryKey", "KeyConfirmation", "Repair", "BackupList", "RunRequest", "CopyList", "NewFolder", "RunList",
	"RestoreSourceList", "SnapshotList", "Search", "DestinationTestResult", "SearchResult",
	"DestinationEvent", "DestinationChanged", "DestinationRemoved", "JobEvent", "JobChanged", "JobRemoved", "RunProgressed",
	"Operation", "Problem", "Event", "OperationUpdated", "OperationProgress",
}

// properties are s's fields and which of them it requires, with those of
// what it is made of.
func properties(s *openapi3.Schema) (props map[string]bool) {
	props = map[string]bool{}
	for name := range s.Properties {
		props[name] = slices.Contains(s.Required, name)
	}
	for _, part := range s.AllOf {
		for name, required := range properties(part.Value) {
			props[name] = required
		}
	}
	return props
}

// TestSchemas keeps each Go type's JSON the schema's: the same fields, and
// none left out when empty that the schema requires.
func TestSchemas(t *testing.T) {
	doc, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	for name, ref := range doc.Components.Schemas {
		props := properties(ref.Value)
		v, ok := types[name]
		if !ok {
			if len(props) > 0 && !slices.Contains(skip, name) {
				t.Errorf("%s: no Go type", name)
			}
			continue
		}
		typ := reflect.TypeOf(v)
		have := map[string]bool{}
		for _, f := range reflect.VisibleFields(typ) {
			tag := f.Tag.Get("json")
			if tag == "" || tag == "-" {
				continue
			}
			field, opts, _ := strings.Cut(tag, ",")
			have[field] = opts != "omitempty" && opts != "omitzero"
		}
		for prop, required := range props {
			always, ok := have[prop]
			switch {
			case !ok && name == "Places" && prop == "settings":
				// The handler adds it.
			case !ok:
				t.Errorf("%s: %s missing in %s", name, prop, typ)
			case required && !always:
				t.Errorf("%s: %s: required in the contract, and %s leaves it out when empty", name, prop, typ)
			}
			delete(have, prop)
		}
		for field := range have {
			t.Errorf("%s: %s of %s not in the contract", name, field, typ)
		}
	}
}
