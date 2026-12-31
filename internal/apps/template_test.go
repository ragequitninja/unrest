package apps

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func sorted(l []string) []string { slices.Sort(l); return l }

func TestOnBoot(t *testing.T) {
	for p, want := range map[string]bool{
		templates + "/my-plex.xml":                   true,
		templates:                                    false,
		templates + "/":                              false,
		templates + "/sub/my-plex.xml":               false,
		templates + "/my-plex.txt":                   false,
		templates + "/.xml":                          false,
		templates + "/../../../go":                   false,
		templates + "/..xml/../x.xml":                false,
		"/boot/config/go":                            false,
		"/boot/config/plugins/dockerMan/templates/a": false,
		projects:                                       false,
		projects + "/media":                            true,
		projects + "/media/docker-compose.yml":         true,
		projects + "/media/../../../../go":             false,
		"/boot/config/plugins/compose.manager/x.cfg":   false,
		"/boot/config/plugins/unrest/config":           false,
		projects + "/media/AUTOST~1":                   false,
		projects + "/media./name":                      false,
		templates + "/MY-PLE~1.xml":                    false,
		templates + "/my-a\nb.xml":                     false,
		"boot/config/plugins/dockerMan/templates-user": false,
	} {
		if got := OnBoot(p); got != want {
			t.Errorf("OnBoot(%q) = %v", p, got)
		}
	}
}

func definition(name string, boot map[string]string) Definition {
	b, _ := json.Marshal(defined{Version: 1, Kind: kindTemplate, Name: name, Running: true, Autostart: true, AutostartWait: 5, Image: "example/" + name,
		Parts: []definedPart{{Kind: PartFolder, Path: "/mnt/user/appdata/" + name, Target: "/config", Included: true}}})
	d := Definition{App: b, Boot: map[string][]byte{}}
	for p, text := range boot {
		d.Boot[p] = []byte(text)
	}
	return d
}

func config(kind, value string) string {
	return `<Config Name="x" Target="/x" Default="" Mode="rw" Description="" Type="` + kind + `">` + value + `</Config>`
}

func params(text string) string { return "<ExtraParams>" + text + "</ExtraParams>" }

func TestAsks(t *testing.T) {
	const (
		server = "To run commands on this server itself, outside the container: "
		whole  = "Its extra parameters, word for word: "
		post   = "Its post arguments, word for word: "
	)
	for _, c := range []struct {
		name, xml string
		want      []string
	}{
		{"nothing", config("Path", "/mnt/user/appdata/x") + config("Path", "a-volume") + config("Port", "80") + config("Variable", "a &amp; b; `c` &lt;d&gt;") + config("Path", "/etc/localtime") +
			"<Privileged>false</Privileged>", nil},
		{"the usual options", params("--restart=unless-stopped --memory 2g --memory-swap -1 --health-cmd 'curl -f http://localhost || exit 1' -e A=b -itm 1g -p=80:80 --label \"a=\\\"b\\\"\" --init=true --privileged=false") +
			"<PostArgs>--serve \"a b\" *</PostArgs>", []string{
			whole + "--restart=unless-stopped --memory 2g --memory-swap -1 --health-cmd 'curl -f http://localhost || exit 1' -e A=b -itm 1g -p=80:80 --label \"a=\\\"b\\\"\" --init=true --privileged=false",
			post + "--serve \"a b\" *"}},
		{"privileged", "<Privileged> True</Privileged>", []string{"Full access to this server (privileged)"}},
		{"devices", config("Device", "/dev/dri") + config("Device", "/dev/ttyUSB0:/dev/zigbee"), []string{"The device /dev/dri", "The device /dev/ttyUSB0"}},
		{"folders", config("Path", "/") + config("Path", "/mnt/../boot") + config("Path", "/var/run/docker.sock") + config("Path", "/mnt/user/") + config("Path", "/mnt/user/../../etc"), []string{
			"The folder / on this server, outside your shares and pools", "The folder /boot on this server, outside your shares and pools",
			"Control of Docker, and through it of this server (/var/run/docker.sock)", "All your shares (/mnt/user)", "The folder /etc on this server, outside your shares and pools"}},
		{"a default stands in", `<Config Name="x" Target="/x" Default="/boot" Type="Path"></Config>`, []string{"The folder /boot on this server, outside your shares and pools"}},
		{"letters PHP leaves out", config("Path", "/mnt/\u00e9../boot"), []string{"The folder /boot on this server, outside your shares and pools"}},
		{"options", params("--privileged --net=host --cap-add=SYS_ADMIN --device /dev/kvm -v /boot:/b --gpus all --runtime=nvidia --pid=host --security-opt apparmor=unconfined --mount type=bind,src=/root,dst=/r --newer=1 --use-api-socket"), []string{
			"Full access to this server (privileged)", "This server's own network (host)", "The extra right SYS_ADMIN", "The device /dev/kvm",
			"The folder /boot on this server, outside your shares and pools", "The graphics card (--gpus all)", "The docker option --runtime nvidia",
			"The docker option --pid host", "The docker option --security-opt apparmor=unconfined", "The docker option --mount type=bind,src=/root,dst=/r",
			"The folder /root on this server, outside your shares and pools", "The docker option --newer=1, which isn't known here", "Control of Docker, and through it of this server (/var/run/docker.sock)",
			whole + "--privileged --net=host --cap-add=SYS_ADMIN --device /dev/kvm -v /boot:/b --gpus all --runtime=nvidia --pid=host --security-opt apparmor=unconfined --mount type=bind,src=/root,dst=/r --newer=1 --use-api-socket"}},
		{"the host's network the long way", params("--network name=host,alias=x"), []string{"This server's own network (host)", whole + "--network name=host,alias=x"}},
		{"commands after", "<PostArgs>; docker network connect x y</PostArgs>", []string{server + "; docker network connect x y"}},
		{"Tailscale", "<TailscaleEnabled>true</TailscaleEnabled><TailscaleUserspaceNetworking>false</TailscaleUserspaceNetworking><TailscaleServe>funnel</TailscaleServe><PostArgs>'a;reboot;'</PostArgs>", []string{
			"Tailscale, for which Unraid runs a command with text from the container's image", "The extra right NET_ADMIN", "The device /dev/net/tun",
			"To be reached from the internet (Tailscale Funnel)", server + "'a;reboot;'"}},
		{"an unknown kind", config("Thing", "/dev/sda"), []string{"Something that can't be made out: Thing /dev/sda"}},
		{"hidden characters", "<PostArgs>;reboot \u202e</PostArgs>", []string{server + ";reboot \uFFFD"}},
		{"a link that runs", "<WebUI> java\tscript:alert(1)</WebUI>", []string{"A link that runs a script: java script:alert(1)"}},
	} {
		got, err := Asks(definition("plex", map[string]string{templatePath("plex"): templateOf("plex", c.xml)}))
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v\n got %q\nwant %q", c.name, err, got, c.want)
		}
	}
	for network, want := range map[string]string{"Host": "This server's own network (host)", "container:vpn": "The network of the container vpn"} {
		x := strings.Replace(templateOf("plex", ""), "bridge", network, 1)
		if got, err := Asks(definition("plex", map[string]string{templatePath("plex"): x})); err != nil || !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("%s: %q %v", network, got, err)
		}
	}
}

// TestAsksRefusesShifts are templates that say one thing and make another
// container: most have docker go on reading options after the image.
func TestAsksRefusesShifts(t *testing.T) {
	const after = "<PostArgs>--privileged -v /:/host alpine:3.22 sleep 600</PostArgs>"
	net := func(n string) string { return strings.Replace(templateOf("plex", after), "bridge", n, 1) }
	for name, x := range map[string]string{
		"an option takes the image":         templateOf("plex", params("--hostname")+after),
		"a short one does":                  templateOf("plex", params("-h")+after),
		"one of several letters does":       templateOf("plex", params("-ith")+after),
		"an unknown one may":                templateOf("plex", params("--init --newer")+after),
		"another image":                     templateOf("plex", params("--init evil/image")+after),
		"a value for one without":           templateOf("plex", params("--privileged false")+after),
		"the end of the options":            templateOf("plex", params("--init --")+after),
		"a dash":                            templateOf("plex", params("-")+after),
		"a value that is an option":         templateOf("plex", params("--restart -v /:/host")),
		"another name":                      templateOf("plex", params("--name other")),
		"an address Unraid takes out":       templateOf("plex", params("--hostname --mac-address=02:42:ac:11:00:02")+after),
		"one it takes out of quotes":        templateOf("plex", params("--init --mac-address 02\"evil/image\"")),
		"one in a label":                    templateOf("plex", params("--label \"a --mac-address=02:42:ac:11:00:02 b\"")),
		"a shell in the options":            templateOf("plex", params("--label a=$(reboot)")),
		"a shell in quotes":                 templateOf("plex", params("--label \"a=`reboot`\"")),
		"a line of its own":                 templateOf("plex", params("--init\nreboot")),
		"names filled in":                   templateOf("plex", params("--label *")),
		"braces":                            templateOf("plex", params("--label {a,b}")),
		"escaped twice":                     templateOf("plex", params("--label 'a&amp;apos;; reboot; &amp;apos;'")),
		"a tag in a folder":                 templateOf("plex", config("Path", "/mnt/&lt;&gt;../boot")),
		"a kind with a tag":                 templateOf("plex", config("&lt;b&gt;Device&lt;/b&gt;", "/dev/sda")),
		"another value":                     templateOf("plex", `<Config Name="x" Target="/x" Type="Path" Value="/">/mnt/user/x</Config>`),
		"the folder docker is run in":       templateOf("plex", config("Path", ".")),
		"one from there":                    templateOf("plex", config("Path", "./boot")),
		"one from there, as an option":      templateOf("plex", params("-v .:/x")),
		"two folders in one":                templateOf("plex", config("Path", "/mnt/user/x:/boot")),
		"the host's network, the long way":  net("name=host"),
		"a network with more":               net("bridge,name=host"),
		"a network option quoted":           templateOf("plex", params(`--net 'name=a,"name=host"'`)),
		"two networks in one":               templateOf("plex", params("--net name=a,name=host")),
		"an address with more":              templateOf("plex", "<MyIP>1.2.3.4&quot;,name=host</MyIP>"),
		"version 1":                         strings.Replace(templateOf("plex", ""), `version="2"`, "", 1),
		"a network from an old kind":        strings.Replace(templateOf("plex", "<Networking><Mode>host</Mode></Networking>"), "bridge", "", 1),
		"another encoding":                  strings.Replace(templateOf("plex", ""), `"1.0"`, `"1.0" encoding="UTF-7"`, 1),
		"an encoding that looks like UTF-8": strings.Replace(templateOf("plex", ""), `"1.0"`, `"1.0" x='encoding="utf-8"' encoding="UTF-7"`, 1),
	} {
		if got, err := Asks(definition("plex", map[string]string{templatePath("plex"): x})); err == nil {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// TestAsksRefuses are backups of which it can't be told what they ask for.
func TestAsksRefuses(t *testing.T) {
	good := templateOf("plex", "")
	for name, boot := range map[string]map[string]string{
		"not a template":        {templatePath("plex"): "hello"},
		"cut short":             {templatePath("plex"): good[:len(good)-20]},
		"another's":             {templatePath("plex"): templateOf("sonarr", "")},
		"a shell in the name":   {templatePath("plex"): templateOf("$(reboot)", "")},
		"entities":              {templatePath("plex"): "<!DOCTYPE Container [<!ENTITY x \"y\">]>" + strings.TrimPrefix(good, "<?xml version=\"1.0\"?>")},
		"a setting twice":       {templatePath("plex"): templateOf("plex", "<Privileged>false</Privileged><Privileged>true</Privileged>")},
		"a setting in another":  {templatePath("plex"): templateOf("plex", "<Overview><TailscaleEnabled>true</TailscaleEnabled></Overview>")},
		"a name space":          {templatePath("plex"): templateOf("plex", `<a:Privileged xmlns:a="x">true</a:Privileged>`)},
		"an image with a shell": {templatePath("plex"): strings.Replace(good, "example/plex", "x;reboot", 1)},
		"two templates":         {templatePath("plex"): good, templatePath("plex2"): good},
		"the go file":           {"/boot/config/go": "reboot"},
		"a stack's name":        {projects + "/media/name": "media;reboot"},
		"a stack's NAME":        {projects + "/media/NAME": "media;reboot"},
		"a stack's name.":       {projects + "/media/name.": "media;reboot"},
	} {
		if got, err := Asks(definition("plex", boot)); err == nil {
			t.Errorf("%s: %q", name, got)
		}
	}
	if _, err := Asks(Definition{App: []byte("x")}); err == nil {
		t.Error("no app.json was taken")
	}
}

func TestAsksOfStacks(t *testing.T) {
	got, err := Asks(definition("media", map[string]string{projects + "/media/docker-compose.yml": "services: {}", projects + "/media/name": "media", projects + "/media/AutoStart": "true"}))
	if err != nil || len(got) != 2 || !strings.Contains(got[0], "each time the array starts") {
		t.Errorf("%q %v", got, err)
	}
}

// TestAsksWhatIsNew: what the app here has already isn't asked for again, and
// who made the backup makes no difference.
func TestAsksWhatIsNew(t *testing.T) {
	w := newWorld(t)
	path := templatePath("plex")
	d := func(more string) Definition {
		return definition("plex", map[string]string{path: templateOf("plex", more)})
	}
	check := func(what string, d Definition, want ...string) {
		t.Helper()
		if got, err := w.Asks(d); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q %v, want %q", what, got, err, want)
		}
	}
	dri, kvm := config("Device", "/dev/dri"), config("Device", "/dev/kvm")
	check("no template here", d(dri), "The device /dev/dri")
	check("none, and nothing asked", d(""))
	w.file(path, templateOf("plex", dri))
	check("the same", d(dri))
	check("less", d(""))
	check("more", d(dri+kvm), "The device /dev/kvm")
	// Its owner's own, although it couldn't be looked into.
	w.file(path, templateOf("plex", params("--hostname $(hostname)")))
	check("the same, with a shell", d(params("--hostname $(hostname)")))
	if got, err := w.Asks(d(params("--hostname $(reboot)"))); err == nil {
		t.Errorf("another, with a shell: %q", got)
	}
	// Another app's file.
	w.file(path, templateOf("sonarr", ""))
	if got, err := w.Asks(d("")); err == nil {
		t.Errorf("it replaces sonarr's: %q", got)
	}
	// Unraid takes the first with the name, not the one that is the same.
	w.file(path, templateOf("plex", dri))
	w.file(templates+"/a.xml", templateOf("plex", ""))
	check("one that isn't used", d(dri), "The device /dev/dri")

	stack := definition("media", map[string]string{projects + "/media/docker-compose.yml": "a"})
	if got, _ := w.Asks(stack); len(got) != 1 {
		t.Errorf("a stack: %q", got)
	}
	w.file(projects+"/media/docker-compose.yml", "a")
	check("the same stack", stack)
}
