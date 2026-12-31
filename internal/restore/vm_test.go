package restore

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/restic"
	"github.com/ragequitninja/unrest/internal/vms"
)

const (
	homeID   = "vm:Home"
	homeUUID = "5b0c6a3e-8f3d-4e0a-9d55-6a1f0e7c2b11"
)

// machine stores a backup of Home that has paths besides what says how to make
// it again.
func (w *world) machine(paths ...string) string {
	w.t.Helper()
	def := vms.Folder(homeID)
	w.e.Files[def+"/vm.json"] = fmt.Sprintf(`{"version":1,"kind":"vm","name":"Home","uuid":%q}`, homeUUID)
	w.e.Files[def+"/domain.xml"] = "<domain><name>Home</name><uuid>" + homeUUID + "</uuid></domain>"
	for _, p := range paths {
		if _, ok := w.e.Files[p]; !ok {
			w.e.Files[p] = "a disk"
		}
	}
	s, err := w.e.Backup(context.Background(), repo("local"), append([]string{def}, paths...),
		restic.BackupOptions{Tags: []string{jobs.BackupTag("vms"), homeID, "folder:" + jobs.FolderKey(def)}, Host: server, Time: noon}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return s.SnapshotID
}

func TestRestoreMachine(t *testing.T) {
	w := newWorld(t)
	disk := filepath.Join(w.tmp, "domains", "Home", "vdisk1.img")
	snap := w.machine(disk)
	w.write(disk, "newer")

	all, err := w.r.Sources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(s Source) bool { return s.Kind == KindVM })
	if i < 0 || all[i].Name != homeID || !all[i].InPlace || slices.ContainsFunc(all, func(s Source) bool { return strings.Contains(s.Name, vms.Definitions) }) {
		t.Errorf("sources %+v", all)
	}
	in := AppInput{DestinationID: "local", Snapshot: snap, App: homeID}
	sp, work, err := w.r.appRun(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := work(context.Background(), record(sp)); err != nil {
		t.Fatal(err)
	}
	if w.read(disk) != "a disk" || w.read(disk+aside) != "newer" {
		t.Errorf("the disk is %q, and %q was set aside", w.read(disk), w.read(disk+aside))
	}
	if len(w.as.made) != 1 || !strings.Contains(string(w.as.made[0].Inspect), homeUUID) || len(w.as.made[0].Boot) > 0 {
		t.Errorf("made %+v", w.as.made)
	}
	if len(w.r.unfinished()) > 0 {
		t.Errorf("unfinished %+v", w.r.unfinished())
	}
}

// Only the owner's files and a machine's own NVRAM and TPM state go back.
func TestRestoreMachineElsewhere(t *testing.T) {
	for p, want := range map[string]int{
		vms.NVRAM + "/" + homeUUID + "_VARS.fd":                     0,
		vms.TPM + "/" + homeUUID:                                    0,
		vms.NVRAM + "/c1d2f7a8-3b64-4c19-8a0e-92e5d4b7f603_VARS.fd": http.StatusBadRequest,
		"/etc/cron.d/x":   http.StatusBadRequest,
		"/boot/config/go": http.StatusConflict,
		"/boot/config/plugins/dockerMan/templates-user/my-Home.xml": http.StatusConflict,
		volumes + "/notes_data/_data":                               http.StatusBadRequest,
	} {
		w := newWorld(t)
		snap := w.machine(p)
		_, _, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: snap, App: homeID})
		if err == nil && want != 0 || want != 0 && status(err) != want {
			t.Errorf("%s: %v", p, err)
		}
		// The test's folders have no root there; the server's do.
		if want == 0 && err != nil && !strings.Contains(err.Error(), "isn't in a share") {
			t.Errorf("%s: %v", p, err)
		}
	}
	w := newWorld(t)
	w.as.docker = "down"
	if _, _, err := w.r.appRun(context.Background(), AppInput{DestinationID: "local", Snapshot: w.machine(), App: homeID}); err == nil || !strings.Contains(err.Error(), "The VM manager isn't running") {
		t.Errorf("without the VM manager: %v", err)
	}
}

func TestMendKinds(t *testing.T) {
	w := newWorld(t)
	u := Unfinished{RunID: "r1", App: homeID, Title: "Home", New: []string{filepath.Join(w.tmp, "gone")}}
	if err := w.r.note(u); err != nil {
		t.Fatal(err)
	}
	w.r.cut = []string{"r1"}
	if w.r.Mend(false, func(string) bool { t.Error("asked of a machine"); return true }); len(w.r.unfinished()) != 1 {
		t.Error("the apps' turn took a machine")
	}
	if w.r.Mend(true, func(string) bool { return true }); len(w.r.unfinished()) != 0 {
		t.Error("the machines' turn left it")
	}
	u.Moved = []moved{{Path: "/mnt/user/domains/x", To: "/mnt/user/domains/x" + aside}}
	if got := w.r.Advice(u); !strings.Contains(got, "on the VMs page") {
		t.Errorf("advice %q", got)
	}
}
