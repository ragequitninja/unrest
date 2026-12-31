package fakehost

import (
	"fmt"
	"path"

	"github.com/ragequitninja/unrest/internal/jobs"
	"github.com/ragequitninja/unrest/internal/vms"
)

const domains = "/mnt/user/domains"

// guest is one of the server's virtual machines.
type guest struct {
	name, uuid string
	runs       bool
	// more is what else is in its definition.
	more string
}

var guests = []guest{
	{name: "Home Assistant", uuid: "5b0c6a3e-8f3d-4e0a-9d55-6a1f0e7c2b11", runs: true},
	{name: "Windows 11", uuid: "c1d2f7a8-3b64-4c19-8a0e-92e5d4b7f603", more: `
    <disk type='block' device='disk'>
      <driver name='qemu' type='raw'/>
      <source dev='/dev/disk/by-id/ata-Samsung_SSD_870_EVO_1TB_S5Y2NJ0R'/>
      <target dev='hdd' bus='virtio'/>
    </disk>`},
}

func (g guest) id() string { return jobs.VMPrefix + g.name }

func (g guest) disk() string { return path.Join(domains, g.name, "vdisk1.img") }

func (g guest) nvram() string { return path.Join(vms.NVRAM, g.uuid+"_VARS-pure-efi.fd") }

func (g guest) paths() []string { return []string{vms.Folder(g.id()), g.disk(), g.nvram()} }

func (g guest) definition() string {
	return fmt.Sprintf(`<domain type='kvm'>
  <name>%s</name>
  <uuid>%s</uuid>
  <os>
    <type arch='x86_64' machine='pc-q35-9.2'>hvm</type>
    <nvram>%s</nvram>
  </os>
  <devices>
    <emulator>/usr/local/sbin/qemu</emulator>
    <disk type='file' device='disk'>
      <driver name='qemu' type='raw' cache='writeback'/>
      <source file='%s'/>
      <target dev='hdc' bus='virtio'/>
    </disk>%s
  </devices>
</domain>
`, g.name, g.uuid, g.nvram(), g.disk(), g.more)
}

// described is its vm.json.
func (g guest) described() string {
	return fmt.Sprintf(`{"version":1,"os":"unraid","os_version":"7.4.0","kind":"vm","name":%q,"uuid":%q,"autostart":%v,"running":%v,"parts":[{"kind":"disk","path":%q,"included":true},{"kind":"nvram","path":%q,"included":true}]}
`, g.name, g.uuid, g.runs, g.runs, g.disk(), g.nvram())
}

func newMachines(h *Host) *vms.Fake {
	f := &vms.Fake{Host: h}
	for _, g := range guests {
		m := vms.FakeMachine{Name: g.name, UUID: g.uuid, State: "shut off", Autostart: g.runs, XML: g.definition()}
		if g.runs {
			m.State = "running"
		}
		f.Add(m)
	}
	return f
}
