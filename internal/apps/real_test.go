package apps

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ragequitninja/unrest/internal/array"
	"github.com/ragequitninja/unrest/internal/docker"
	"github.com/ragequitninja/unrest/internal/folders"
	"github.com/ragequitninja/unrest/internal/repository/repotest"
)

// realWorld is a throwaway server with a real Docker and Unraid's own Docker
// manager, for which UNREST_TEST_DOCKER has to be set. It deletes everything
// in /mnt/user and the user templates of the machine it runs on, and writes
// to /boot and /var.
func realWorld(t *testing.T) *Apps {
	if os.Getenv("UNREST_TEST_DOCKER") == "" {
		t.Skip("UNREST_TEST_DOCKER isn't set")
	}
	staysUp, startAgain, poll = 2*time.Second, []time.Duration{time.Second}, 200*time.Millisecond
	t.Cleanup(func() {
		staysUp, startAgain, poll = time.Millisecond, []time.Duration{time.Millisecond}, time.Millisecond
	})
	clean := func() {
		sh(t, "docker rm -f -v $(docker ps -aq --filter name=ub-test-) >/dev/null 2>&1; docker network rm ub-test-net ub-test-stack_default >/dev/null 2>&1; "+
			"rm -rf /boot/config/plugins/dockerMan/templates-user/* /mnt/user/* /var/run/held.json /var/lib/docker/unraid-autostart /tmp/pwned*; true")
	}
	clean()
	t.Cleanup(clean)
	sh(t, "mkdir -p /mnt/user/appdata /var/local/emhttp; echo 'fsState=\"Started\"' >/var/local/emhttp/var.ini; "+
		"printf 'DOCKER_ENABLED=\"yes\"\nDOCKER_TIMEOUT=\"5\"\n' >/boot/config/docker.cfg; touch /var/lib/docker/unraid-autostart")
	return realApps(t, repotest.Open(t, filepath.Join(t.TempDir(), "state")))
}

func realApps(t *testing.T, store *repotest.Store) *Apps {
	host := &folders.Fake{Root: "/"}
	host.SetMounts(mounted)
	fs, err := folders.New(store.Repo, host, array.New("/"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fs.Close)
	return New(Options{Engine: docker.New("/var/run/docker.sock"), Repo: store.Repo, Feed: store.Feed, Holders: holders{}, Folders: fs, Host: host, Held: "/var/run/held.json"})
}

func sh(t *testing.T, command string) string {
	t.Helper()
	b, err := exec.Command("sh", "-c", command).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", command, err, b)
	}
	return strings.TrimSpace(string(b))
}

func realTemplate(name, repo, network, more string) string {
	return `<?xml version="1.0"?>
<Container version="2"><Name>` + name + `</Name><Repository>` + repo + `</Repository><Registry/><Network>` + network + `</Network><MyIP/><Shell>sh</Shell>
<Privileged>false</Privileged>` + more + `</Container>`
}

const forever = "<PostArgs>sleep 600</PostArgs>"

// is reports what docker inspect says of a container.
func is(t *testing.T, name, format string) string {
	t.Helper()
	return sh(t, "docker inspect -f '"+format+"' "+name)
}

func realBackup(name, template string) Definition {
	d := definition(name, map[string]string{templatePath(name): template})
	d.Accepted = true
	return d
}

func realRestore(t *testing.T, a *Apps, name string, d Definition) (string, error) {
	t.Helper()
	var log strings.Builder
	sh(t, "mkdir -p /mnt/user/appdata/"+name)
	err, start := a.Restore(t.Context(), "container:"+name, d, &log, func(context.Context) error {
		return os.WriteFile(templatePath(name), d.Boot[templatePath(name)], 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, held := a.getHeld("container:" + name); held && errors.Is(start, ErrNotRemade) {
		t.Error("it is still held")
	}
	return log.String(), start
}

func TestRealRestore(t *testing.T) {
	a := realWorld(t)
	path := config("Path", "/mnt/user/appdata/ub-test-a")
	first := realTemplate("ub-test-a", "alpine:3.22", "bridge", path+forever)
	// It isn't here at all.
	log, start := realRestore(t, a, "ub-test-a", realBackup("ub-test-a", first))
	none(t, start)
	t.Log(log)
	if got := is(t, "ub-test-a", `{{.State.Running}} {{.Config.Image}} {{index .Config.Labels "net.unraid.docker.managed"}} {{range .Mounts}}{{.Source}}{{end}}`); got != "true alpine:3.22 dockerman /mnt/user/appdata/ub-test-a" {
		t.Errorf("made: %s", got)
	}
	if got := sh(t, "cat /var/lib/docker/unraid-autostart"); got != "ub-test-a 5" {
		t.Errorf("autostart: %q", got)
	}
	id := is(t, "ub-test-a", "{{.Id}}")

	// Nothing has changed: it is the same container that starts again.
	_, start = realRestore(t, a, "ub-test-a", realBackup("ub-test-a", first))
	none(t, start)
	if is(t, "ub-test-a", "{{.Id}} {{.State.Running}}") != id+" true" {
		t.Error("it was made again for nothing, or doesn't run")
	}

	// Another image and a variable.
	second := realTemplate("ub-test-a", "busybox:1.37", "bridge", path+forever+
		`<Config Name="V" Target="V" Default="" Mode="" Type="Variable">a $(touch /tmp/pwned1) `+"`touch /tmp/pwned2`"+` "; touch /tmp/pwned3; ' '; touch /tmp/pwned4; '</Config>`)
	_, start = realRestore(t, a, "ub-test-a", realBackup("ub-test-a", second))
	none(t, start)
	if got := is(t, "ub-test-a", `{{.State.Running}} {{.Config.Image}} {{.Config.Env}}`); !strings.HasPrefix(got, "true busybox:1.37 ") || !strings.Contains(got, "V=a $(touch") {
		t.Errorf("made: %s", got)
	}
	if got := sh(t, "ls /tmp | grep pwned || true"); got != "" {
		t.Errorf("a variable reached a shell: %s", got)
	}

	// An image that can't be pulled. The script takes a registry that doesn't
	// answer for a pull that went well, and removes the old one, so that is
	// made again.
	_, start = realRestore(t, a, "ub-test-a", realBackup("ub-test-a", realTemplate("ub-test-a", "127.0.0.1:9/none:1", "bridge", path+forever)))
	notRemade(t, start, "its image 127.0.0.1:9/none:1 couldn't be downloaded", "set up as it was before")
	if got, tmpl := is(t, "ub-test-a", "{{.State.Running}} {{.Config.Image}}"), sh(t, "cat "+templatePath("ub-test-a")); got != "true busybox:1.37" || tmpl != second {
		t.Errorf("the old one isn't as it was: %s\n%s", got, tmpl)
	}

	// Docker won't take its settings, and the script has removed the old one.
	_, start = realRestore(t, a, "ub-test-a", realBackup("ub-test-a", realTemplate("ub-test-a", "busybox:1.37", "bridge", path+forever+"<ExtraParams>--memory=nonsense</ExtraParams>")))
	notRemade(t, start, "Docker wouldn't make its container", "set up as it was before")
	if got := is(t, "ub-test-a", "{{.State.Running}} {{.Config.Image}}"); got != "true busybox:1.37" || sh(t, "cat "+templatePath("ub-test-a")) != second {
		t.Errorf("the old one wasn't made again: %s", got)
	}

	// It ends at once.
	_, start = realRestore(t, a, "ub-test-a", realBackup("ub-test-a", realTemplate("ub-test-a", "busybox:1.37", "bridge", path+"<PostArgs>sh -c \"exit 9\"</PostArgs>")))
	notRemade(t, start, "with code 9", "Its log")

	_, start = realRestore(t, a, "ub-test-a", realBackup("ub-test-a", realTemplate("ub-test-a", "busybox:1.37", "ub-test-net", path+forever)))
	notRemade(t, start, "the Docker network ub-test-net", "Make that network")
	sh(t, "docker network create ub-test-net")
	_, start = realRestore(t, a, "ub-test-a", realBackup("ub-test-a", realTemplate("ub-test-a", "busybox:1.37", "ub-test-net", path+forever)))
	none(t, start)
	if got := is(t, "ub-test-a", "{{.HostConfig.NetworkMode}}"); got != "ub-test-net" {
		t.Errorf("network: %s", got)
	}
}

// TestRealNoNetwork is why lacks looks for the network first.
func TestRealNoNetwork(t *testing.T) {
	a := realWorld(t)
	sh(t, "mkdir -p "+templates)
	if err := os.WriteFile(templatePath("ub-test-n"), []byte(realTemplate("ub-test-n", "alpine:3.22", "ub-test-net", forever)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Engine.Make(t.Context(), "ub-test-n", testWriter{t}); err != nil {
		t.Fatal(err)
	}
	t.Logf("network of one whose network isn't here: %s", sh(t, "docker inspect -f '{{.HostConfig.NetworkMode}}' ub-test-n 2>&1 || true"))
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) { w.t.Logf("%s", p); return len(p), nil }

// TestRealDependents: one on another's network runs again after that one was
// stopped, and after it was made again.
func TestRealDependents(t *testing.T) {
	a := realWorld(t)
	vpn := realTemplate("ub-test-vpn", "alpine:3.22", "bridge", forever)
	_, start := realRestore(t, a, "ub-test-vpn", realBackup("ub-test-vpn", vpn))
	none(t, start)
	_, start = realRestore(t, a, "ub-test-c", realBackup("ub-test-c", realTemplate("ub-test-c", "alpine:3.22", "container:ub-test-vpn", forever)))
	none(t, start)
	same := func(what string) {
		t.Helper()
		x, c := sh(t, "docker exec ub-test-vpn readlink /proc/self/ns/net"), sh(t, "docker exec ub-test-c readlink /proc/self/ns/net")
		if x != c {
			t.Errorf("%s: the networks are %s and %s", what, x, c)
		}
	}
	same("made")
	err, start := a.Hold(t.Context(), "container:ub-test-vpn", How{Mode: Stop}, testWriter{t}, func(context.Context) error {
		if got := sh(t, "docker ps -q --filter name=ub-test-"); got != "" {
			t.Errorf("still running: %s", got)
		}
		return nil
	})
	none(t, err, start)
	same("held")
	_, start = realRestore(t, a, "ub-test-vpn", realBackup("ub-test-vpn", strings.Replace(vpn, "alpine:3.22", "busybox:1.37", 1)))
	none(t, start)
	same("made again")
}

// TestRealHostile: what Asks says reaches a shell does, and only that.
func TestRealHostile(t *testing.T) {
	a := realWorld(t)
	d := realBackup("ub-test-h", realTemplate("ub-test-h", "alpine:3.22", "bridge", "<PostArgs>sleep 600; touch /tmp/pwned1</PostArgs>"))
	d.Accepted = false
	err, _ := a.Restore(t.Context(), "container:ub-test-h", d, testWriter{t}, func(context.Context) error { t.Error("put back unasked"); return nil })
	if err == nil {
		t.Error("it wasn't refused")
	}
	d.Accepted = true
	_, start := realRestore(t, a, "ub-test-h", d)
	none(t, start)
	if sh(t, "ls /tmp | grep pwned || true") != "pwned1" {
		t.Error("post arguments don't reach a shell: Asks says they do")
	}
	sh(t, "rm -f /tmp/pwned*")

	// Every setting Asks has nothing to say of, with a shell's characters in it.
	const bad = "x$(touch /tmp/pwned)`touch /tmp/pwned`&quot;;touch /tmp/pwned;&quot;&apos;;touch /tmp/pwned;&apos;"
	quiet := "<Overview>" + bad + "</Overview><Icon>" + bad + "</Icon><WebUI>" + bad + "</WebUI><Shell>" + bad + "</Shell><CPUset></CPUset><Support>" + bad + "</Support><Registry>" + bad + "</Registry>" +
		config("Variable", bad) + config("Label", bad) + config("Path", "/mnt/user/appdata/ub-test-h/"+bad)
	d = realBackup("ub-test-h", realTemplate("ub-test-h", "alpine:3.22", "bridge", quiet+forever))
	if asks, err := Asks(d); err != nil || len(asks) != 1 {
		t.Fatalf("%q %v", asks, err)
	}
	log, start := realRestore(t, a, "ub-test-h", d)
	t.Logf("%s %v", log, start)
	if got := sh(t, "ls /tmp | grep pwned || true"); got != "" {
		t.Error("something Asks doesn't tell of reached a shell")
	}
	if got := sh(t, "cat "+templatePath("ub-test-h")); got != string(d.Boot[templatePath("ub-test-h")]) {
		t.Error("it isn't made from the template that was asked about")
	}
}

// TestRealDockerRestarts: Docker goes while an app is held, and the app is
// started once it is back. Apps follows it all the while.
func TestRealDockerRestarts(t *testing.T) {
	a := realWorld(t)
	sh(t, "docker run -d --name ub-test-r alpine:3.22 sleep 600")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Watch(ctx) }()
	defer func() { cancel(); <-done }()
	err, start := a.Hold(t.Context(), "container:ub-test-r", How{Mode: Stop}, testWriter{t}, func(context.Context) error {
		sh(t, "kill $(cat /var/run/docker.pid); while [ -e /var/run/docker.pid ]; do sleep 0.2; done")
		return nil
	})
	none(t, err)
	says(t, start, "once Docker runs again")
	if s := a.Docker(); s.State != Down {
		t.Errorf("%+v", s)
	}
	cmd := exec.Command("sh", "-c", "exec dockerd-entrypoint.sh dockerd --host=unix:///var/run/docker.sock >/var/log/dockerd.log 2>&1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
		if b, _ := exec.Command("docker", "inspect", "-f", "{{.State.Running}}", "ub-test-r").Output(); strings.TrimSpace(string(b)) == "true" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("it wasn't started")
		}
	}
	time.Sleep(time.Second)
	if _, held := a.getHeld("container:ub-test-r"); held || a.Docker().State != On {
		t.Error("it is still held")
	}
}

// TestRealDaemonIsKilled: what a daemon left is started by the next, also when
// the script was making a container at the time.
func TestRealDaemonIsKilled(t *testing.T) {
	a := realWorld(t)
	sh(t, "docker run -d --name ub-test-k alpine:3.22 sleep 600; docker create --name ub-test-off alpine:3.22 sleep 600")
	_, p := a.take("container:ub-test-k")
	none(t, a.stop(t.Context(), p, nil, testWriter{t}))
	a = realApps(t, repotest.Open(t, filepath.Join(t.TempDir(), "state")))
	a.take("")
	if is(t, "ub-test-k", "{{.State.Running}}") != "true" || is(t, "ub-test-off", "{{.State.Running}}") != "false" {
		t.Error("they aren't as they were")
	}
}

// TestRealStack: compose's own labels give the order its containers are
// started and their commands are run in.
func TestRealStack(t *testing.T) {
	a := realWorld(t)
	sh(t, `mkdir -p /mnt/user/stacks/ub && cat >/mnt/user/stacks/ub/docker-compose.yml <<'END'
name: ub-test-stack
services:
  a-web:
    image: alpine:3.22
    init: true
    command: sleep 600
    volumes: ["/mnt/user/appdata/ub:/data"]
    depends_on: {z-db: {condition: service_healthy}}
  z-db:
    image: alpine:3.22
    init: true
    command: sh -c "rm -f /ok; sleep 4; touch /ok; sleep 600"
    volumes: ["/mnt/user/appdata/ub:/var/lib/db"]
    healthcheck: {test: "test -e /ok", interval: 1s, retries: 60}
END
docker compose -f /mnt/user/stacks/ub/docker-compose.yml up -d 2>&1`)
	_, p := a.take("ub-test-stack")
	if p == nil || strings.Join(p.Containers, " ") != "ub-test-stack-z-db-1 ub-test-stack-a-web-1" || p.def.ProjectDir != "/mnt/user/stacks/ub" {
		t.Fatalf("%+v", p)
	}
	want := []Mount{{Container: "ub-test-stack-z-db-1", Target: "/var/lib/db"}, {Container: "ub-test-stack-a-web-1", Target: "/data"}}
	if i := slices.IndexFunc(p.Parts, func(o Part) bool { return o.Kind == PartFolder }); i < 0 || !slices.Equal(p.Parts[i].Mounts, want) {
		t.Errorf("its parts are %+v", p.Parts)
	}
	how := How{Mode: Stop, Commands: map[string]string{"ub-test-stack-a-web-1": "echo web >>/data/ran", "ub-test-stack-z-db-1": "echo db >>/var/lib/db/ran"}}
	err, start := a.Hold(t.Context(), "ub-test-stack", how, testWriter{t}, func(context.Context) error {
		if b, err := os.ReadFile("/mnt/user/appdata/ub/ran"); err != nil || string(b) != "db\nweb\n" {
			t.Errorf("the commands wrote %q, %v", b, err)
		}
		return nil
	})
	none(t, err, start)
	db, web := is(t, "ub-test-stack-z-db-1", "{{.State.StartedAt}}"), is(t, "ub-test-stack-a-web-1", "{{.State.StartedAt}}")
	x, _ := time.Parse(time.RFC3339Nano, db)
	y, _ := time.Parse(time.RFC3339Nano, web)
	if d := y.Sub(x); d < 3*time.Second {
		t.Errorf("web was started %v after db, which takes 4 seconds to be well", d)
	}
}

// TestRealCutShort ends the making of a container at one moment after another.
// The app always runs in the end, by this daemon or the next.
func TestRealCutShort(t *testing.T) {
	a := realWorld(t)
	images := []string{"alpine:3.22", "busybox:1.37"}
	tmpl := func(n int) string {
		return realTemplate("ub-test-x", images[n%2], "bridge", "<ExtraParams>--init</ExtraParams>"+forever)
	}
	_, start := realRestore(t, a, "ub-test-x", realBackup("ub-test-x", tmpl(0)))
	none(t, start)
	for n := 1; n < 25; n++ {
		stays := n%2 == 0
		// The script takes about two seconds.
		after := time.Duration(n) * 100 * time.Millisecond
		ctx, cancel := context.WithCancel(t.Context())
		a.Stays = func() bool { return stays && ctx.Err() != nil }
		d := realBackup("ub-test-x", tmpl(n))
		err, start := a.Restore(ctx, "container:ub-test-x", d, &strings.Builder{}, func(context.Context) error {
			time.AfterFunc(after, cancel)
			return os.WriteFile(templatePath("ub-test-x"), d.Boot[templatePath("ub-test-x")], 0o600)
		})
		none(t, err)
		if stays && ctx.Err() != nil {
			a = realApps(t, repotest.Open(t, filepath.Join(t.TempDir(), "state")))
			a.take("")
		}
		cancel()
		state := sh(t, "docker inspect -f '{{.State.Running}} {{.Config.Image}}' ub-test-x 2>&1 || true")
		made := strings.Contains(sh(t, "cat "+templatePath("ub-test-x")), images[n%2])
		t.Logf("%v, the array stops: %v: %s, the new template is there: %v, %v", after, stays, state, made, start)
		if state != "true "+images[n%2] && state != "true "+images[(n+1)%2] {
			t.Errorf("it doesn't run")
		}
		if made != strings.HasSuffix(state, images[n%2]) {
			t.Error("its template isn't the one it was made from")
		}
		if _, held := a.getHeld("container:ub-test-x"); held {
			t.Error("it is still held")
		}
	}
}

// TestRealEaten: an option that takes the image for its value would have
// docker read PostArgs as options.
func TestRealEaten(t *testing.T) {
	a := realWorld(t)
	d := realBackup("ub-test-s", realTemplate("ub-test-s", "alpine:3.22", "bridge", "<ExtraParams>--hostname</ExtraParams><PostArgs>--privileged -v /:/host alpine:3.22 sleep 600</PostArgs>"))
	err, _ := a.Restore(t.Context(), "container:ub-test-s", d, testWriter{t}, func(context.Context) error { t.Error("put back"); return nil })
	if err == nil {
		t.Error("it wasn't refused")
	}
	// What it would have been, and that the last look finds it.
	sh(t, "mkdir -p "+templates)
	if err := os.WriteFile(templatePath("ub-test-s"), d.Boot[templatePath("ub-test-s")], 0o600); err != nil {
		t.Fatal(err)
	}
	none(t, a.Engine.Make(t.Context(), "ub-test-s", testWriter{t}))
	err = a.fits("ub-test-s", &hold{Only: []string{"image alpine:3.22", "network bridge"}})
	says(t, err, "Full access to this server (privileged), The folder / on this server")
	if got := sh(t, "docker ps -aq --filter name=ub-test-s"); got != "" {
		t.Error("it is still there")
	}
}

func TestRealLink(t *testing.T) {
	a := realWorld(t)
	x := realTemplate("ub-test-l", "alpine:3.22", "bridge", config("Path", "/mnt/user/appdata/ub-test-l/data")+forever)
	d := realBackup("ub-test-l", x)
	sh(t, "mkdir -p /mnt/user/appdata/ub-test-l/data")
	_, start := realRestore(t, a, "ub-test-l", d)
	none(t, start)
	// Its container is the same, and its folder comes back as a link.
	err, start := a.Restore(t.Context(), "container:ub-test-l", d, testWriter{t}, func(context.Context) error {
		sh(t, "rm -r /mnt/user/appdata/ub-test-l/data; ln -s / /mnt/user/appdata/ub-test-l/data")
		return nil
	})
	none(t, err)
	notRemade(t, start, "is a link to / on this server", "renamed")
	if is(t, "ub-test-l", "{{.State.Running}}") != "false" {
		t.Error("it runs with the server's /")
	}
}

// makes is Unraid's own way from a template to a container, for many of them
// in one process: a path a line, answered with a line once docker is done.
const makes = `<?php
$_SERVER['REQUEST_URI'] = '';
$docroot = '/usr/local/emhttp';
error_reporting(0);
require_once "$docroot/webGui/include/Wrappers.php";
require_once "$docroot/plugins/dynamix.docker.manager/include/DockerClient.php";
$var = ['timeZone' => 'UTC', 'NAME' => 'x'];
$custom = DockerUtil::custom();
$subnet = DockerUtil::network($custom);
while ($f = fgets(STDIN)) {
  [$cmd] = xmlToCommand(trim($f));
  exec("($cmd) >/tmp/made 2>&1");
  echo json_encode([$cmd, substr(file_get_contents('/tmp/made'), 0, 300)]), "\n";
}
`

// harmless are the fields of docker inspect that give a container nothing of
// the server's, and compared those that madeOf has.
var (
	harmless = fieldSet("AutoRemove BlkioDeviceReadBps BlkioDeviceReadIOps BlkioDeviceWriteBps BlkioDeviceWriteIOps BlkioWeight BlkioWeightDevice CapDrop ConsoleSize " +
		"CpuCount CpuPercent CpuPeriod CpuQuota CpuRealtimePeriod CpuRealtimeRuntime CpuShares CpusetCpus CpusetMems Dns DnsOptions DnsSearch ExtraHosts Init " +
		"LogConfig Memory MemoryReservation MemorySwap MemorySwappiness NanoCpus OomKillDisable PidsLimit PortBindings PublishAllPorts ReadonlyRootfs RestartPolicy ShmSize StorageOpt Tmpfs Ulimits")
	compared = fieldSet("Annotations Binds CapAdd CgroupParent CgroupnsMode ContainerIDFile DeviceCgroupRules DeviceRequests Devices GroupAdd IpcMode Links MaskedPaths Mounts NetworkMode " +
		"OomScoreAdj PidMode Privileged ReadonlyPaths Runtime SecurityOpt Sysctls UTSMode UsernsMode VolumeDriver VolumesFrom")
)

func fieldSet(l string) map[string]bool {
	out := map[string]bool{}
	for _, k := range strings.Fields(l) {
		out[k] = true
	}
	return out
}

// TestRealFuzz makes containers from templates put together at random, and
// checks that none has anything Asks doesn't know of. What Asks refuses is
// made too, now and then, to see that it is worth refusing.
func TestRealFuzz(t *testing.T) {
	a := realWorld(t)
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 0))
	one := func(l ...string) string { return l[r.IntN(len(l))] }
	some := func(n int, f func() string) string {
		var b strings.Builder
		for range r.IntN(n + 1) {
			b.WriteString(f() + one(" ", " ", " ", "  ", "\t"))
		}
		return b.String()
	}
	names := slices.Sorted(maps.Keys(options))
	value := func() string {
		return one("/:/h", "/boot:/b", "vol:/v", "/mnt/user/a:/a", ".:/x", "host", "name=host", "name=bridge,alias=x", "'name=bridge,\"name=host\"'", "container:ub-test-net", "SYS_ADMIN", "net_admin", "/dev/null", "/dev/zero:/dev/z", "all",
			"02:42:ac:11:00:02", "--mac-address=02:42:ac:11:00:03", "--privileged", "-v", "alpine:3.22", "busybox:1.37", "x", "\"a b\"", "''", "'--privileged'", "1", "64m", "-1", "a=b", "true", "false", "private", "seccomp=unconfined", "systempaths=unconfined",
			"net.ipv4.ip_forward=1", "'c 1:3 rwm'", "type=bind,src=/etc,dst=/e", "type=volume,src=vm,dst=/e,volume-opt=type=none,volume-opt=o=bind,volume-opt=device=/etc", "type=tmpfs,dst=/t", "é", "a\\ b", "$HOME", "*")
	}
	word := func() string {
		switch r.IntN(10) {
		case 0:
			return value()
		case 1:
			return "-" + one("i", "t", "it", "v", "h", "itv", "e", "m", "P", "u", "l", "x", "-", "") + one("", "", "=", "/:/s", "x")
		case 2:
			return "--mac-address" + one(" ", "=") + one("02:42:ac:11:00:02", "02\"alpine:3.22\"", "\"02:42:ac:11:00:02\"")
		case 3:
			return "--" + one("privileged", "init", "read-only", "tty", "use-api-socket", "oom-kill-disable") + one("", "", "=true", "=false", "=1", " true", "=x")
		}
		return "--" + names[r.IntN(len(names))] + one(" ", " ", "=", "=", "") + value()
	}
	setting := func() string {
		kind := one("Path", "Path", "Device", "Variable", "Label", "Port", "path", " Path", "&lt;b&gt;Path&lt;/b&gt;", "&amp;#80;ath")
		v := one("/mnt/user/appdata/x", "/", "/boot", "/mnt/é../boot", "/mnt/../etc", "vol", ".", "./boot", " /etc ", "/mnt/user/x:/etc", "/dev/null", "80", "", "x' --privileged '", "/mnt/&lt;&gt;../boot", "/mnt/&amp;#46;./etc", "a\"$(id)", "/etc/localtime")
		return `<Config Name="x" Target="` + one("/t"+strconv.Itoa(r.IntN(9)), "81", "", "' --privileged '", "/a:/b") + `" Default="` + one("", "/etc", "&amp;#47;boot") + `" Mode="` + one("rw", "ro", "", "rw,slave", "tcp", "x --privileged") + `" Type="` + kind + `"` +
			one("", "", "", "", ` Value="/root"`, ` value="/root"`) + ">" + v + "</Config>"
	}
	template := func() string {
		x := some(3, setting)
		x += "<ExtraParams>" + html.EscapeString(some(3, word)) + "</ExtraParams>"
		if r.IntN(2) == 0 {
			x += "<PostArgs>" + html.EscapeString(some(3, func() string {
				return one("--privileged", "-v /:/host", "alpine:3.22", "sleep 60", "--pid=host", value())
			})) + "</PostArgs>"
		}
		for _, f := range []string{"MyIP", "MyMAC", "CPUset", "Memory", "ExtraNetworks", "TailscaleHostname", "TailscaleParams", "TailscaleStateDir", "WebUI", "Icon"} {
			if r.IntN(8) == 0 {
				x += "<" + f + ">" + html.EscapeString(one("02:42:ac:11:00:09", "x' --privileged '", "0", "64m", "172.17.0.77", "x,name=host", "host", "bridge", "1.2.3.4\",name=host", "\n--privileged", "é' -v /:/x '")) + "</" + f + ">"
			}
		}
		if r.IntN(6) == 0 {
			x += "<TailscaleEnabled>true</TailscaleEnabled><TailscaleIsExitNode>" + one("true", "false") + "</TailscaleIsExitNode><TailscaleUserspaceNetworking>" + one("true", "false") + "</TailscaleUserspaceNetworking>"
		}
		x += "<Privileged>" + one("false", "false", "false", "true", "TRUE") + "</Privileged>"
		return `<?xml version="1.0"?><Container version="` + one("2", "2", "2", "2", "2", "2", "2", "1") + `"><Name>ub-test-z</Name><Repository>` + one("alpine:3.22", "busybox:1.37") + "</Repository><Network>" +
			one("bridge", "bridge", "bridge", "bridge", "host", "Host", "none", "name=host", "bridge,name=host", "container:ub-test-net", "ub-test-net", "") + "</Network>" + x + "</Container>"
	}
	sh(t, "docker network create ub-test-net; docker run -d --name ub-test-net alpine:3.22 sleep 6000; mkdir -p "+templates)
	php := exec.Command("php", "-r", strings.TrimPrefix(makes, "<?php"))
	in, _ := php.StdinPipe()
	out, _ := php.StdoutPipe()
	if err := php.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = php.Wait() }()
	answers := bufio.NewReader(out)
	path := templatePath("ub-test-z")
	run := func(x string) (command []string, inspect []byte) {
		_ = exec.Command("sh", "-c", "docker rm -f -v ub-test-z; docker volume rm vm; rm -f /tmp/x").Run()
		none(t, os.WriteFile(path, []byte(x), 0o600))
		_, _ = io.WriteString(in, path+"\n")
		l, err := answers.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal([]byte(l), &command)
		inspect, _ = a.Engine.Inspect(t.Context(), []string{"ub-test-z"})
		return command, inspect
	}
	fields := func(b []byte) map[string]string {
		var l []struct{ HostConfig map[string]json.RawMessage }
		_ = json.Unmarshal(b, &l)
		out := map[string]string{}
		for k, v := range l[0].HostConfig {
			out[k] = string(v)
		}
		return out
	}
	plain, err := a.Engine.Inspect(t.Context(), []string{"ub-test-net"})
	none(t, err)
	usual, unusual := fields(plain), map[string]string{}
	refused, wrong, taken, made := 0, 0, 0, 0
	for end := time.Now().Add(time.Minute); time.Now().Before(end); {
		x := template()
		_, gs, err := granted(definition("ub-test-z", map[string]string{path: x}))
		var keys []string
		for _, g := range gs {
			keys = append(keys, g.key)
		}
		if err != nil {
			// Shells are left out, as this one runs on the machine itself.
			if refused++; refused%8 == 0 && !strings.ContainsAny(x, "$*;`|") {
				if _, b := run(x); b != nil {
					if more, _ := a.beyond(b, []string{"image alpine:3.22", "image busybox:1.37"}); len(more) > 0 {
						wrong++
					}
				}
			}
			continue
		}
		if taken++; slices.Contains(keys, anything) {
			continue
		}
		command, b := run(x)
		if b == nil {
			continue
		}
		made++
		for k, v := range fields(b) {
			if v != usual[k] && !harmless[k] {
				unusual[k] = v
			}
		}
		if more, err := a.beyond(b, keys); err != nil || len(more) > 0 {
			t.Errorf("not known of: %q %v\n%s\n%s\n%s", more, err, x, command, texts(gs))
		}
	}
	t.Logf("%d templates taken, %d of them made; %d refused, and of the %d of those tried %d came out with more than the usual", taken, made, refused, refused/8, wrong)
	for k := range unusual {
		if !compared[k] {
			t.Errorf("nobody looks at %s: %s", k, unusual[k])
		}
	}
	if made < 50 {
		t.Error("too few were made to tell")
	}
}
