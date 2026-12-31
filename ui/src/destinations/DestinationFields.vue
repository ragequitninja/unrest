<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import { api, must } from '@/api/client'
import type { Destination, Place } from '@/api/types'
import CopyButton from '@/pieces/CopyButton.vue'
import FormRow from '@/pieces/FormRow.vue'
import HintText from '@/pieces/HintText.vue'
import { places } from '@/store'

import { isDevice, usualFolder, type Draft } from './draft'
import { placeText, providerAddress, providers } from './words'

// Where a destination is and how to sign in to it. For one that is saved, where
// it is stays as it is.
const { saved, refusal } = defineProps<{ saved?: Destination; refusal?: string }>()
const d = defineModel<Draft>({ required: true })

const groups = computed(() =>
  [
    { title: 'Unassigned Devices', places: places.value?.devices ?? [] },
    { title: 'Pools', places: places.value?.pools ?? [] },
    { title: 'Array disks', places: places.value?.disks ?? [] },
  ].filter((g) => g.places.length),
)
watch(
  () => d.value.disk.place,
  (now, before) => {
    if (!saved && d.value.disk.folder === usualFolder(before)) d.value.disk.folder = usualFolder(now)
  },
  { flush: 'sync' },
)

const all = computed<Place[]>(() => groups.value.flatMap((g) => g.places))
watch(
  all,
  (now) => {
    if (!saved && !d.value.disk.place && now[0]) d.value.disk.place = now[0].path
  },
  { immediate: true },
)

const secretHint = computed(() => (saved?.s3?.secret_set ? 'Saved. Type a new one to replace it' : ''))

function setProvider() {
  d.value.s3.address = providerAddress[d.value.s3.provider]
}

const sshKey = ref('')
watch(
  () => d.value.kind,
  async (kind) => {
    if (kind !== 'ssh' || sshKey.value) return
    try {
      sshKey.value = must(await api.GET('/v1/destinations/ssh-key')).public_key
    } catch {
      // The row says it isn't there yet.
    }
  },
  { immediate: true },
)
</script>

<template>
  <template v-if="d.kind === 'disk'">
    <FormRow
      v-slot="{ id }"
      label="Disk or pool"
      help="USB disks show here once the Unassigned Devices plugin has mounted them. Nothing is written while the disk is missing."
      :plain="!!saved"
    >
      <span v-if="saved" class="mono">{{ d.disk.place }}</span>
      <template v-else>
        <select :id="id" v-model="d.disk.place" :disabled="!all.length">
          <optgroup v-for="g in groups" :key="g.title" :label="g.title">
            <option v-for="p in g.places" :key="p.path" :value="p.path">
              {{ placeText(p, g.title === 'Unassigned Devices') }}
            </option>
          </optgroup>
        </select>
        <HintText v-if="!all.length" warn text="No disk or pool is mounted now." />
        <HintText
          v-else-if="!isDevice(d.disk.place)"
          warn
          text="On the same server as your files. It gets back files deleted by mistake, but not files lost with the server. Add a destination somewhere else too."
        />
      </template>
    </FormRow>
    <FormRow
      v-slot="{ id }"
      label="Folder on it"
      :help="`Made if it isn't there${isDevice(d.disk.place) ? '' : ', inside a share you have'}.`"
      :plain="!!saved"
    >
      <span v-if="saved" class="mono">{{ d.disk.folder }}</span>
      <input
        v-else
        :id="id"
        v-model="d.disk.folder"
        type="text"
        class="mono"
        :placeholder="isDevice(d.disk.place) ? 'backups' : 'documents/backups'"
        autocomplete="off"
        spellcheck="false"
      />
      <span v-if="!saved && refusal" class="red-text" role="alert">{{ refusal }}</span>
    </FormRow>
  </template>

  <template v-else-if="d.kind === 's3'">
    <FormRow v-slot="{ id }" label="Provider" :plain="!!saved">
      <template v-if="saved">{{ providers[d.s3.provider] }}</template>
      <template v-else>
        <select :id="id" v-model="d.s3.provider" @change="setProvider">
          <option v-for="(name, p) in providers" :key="p" :value="p">{{ name }}</option>
        </select>
      </template>
    </FormRow>
    <FormRow v-slot="{ id }" label="Address" :plain="!!saved">
      <span v-if="saved" class="mono">{{ d.s3.address }}</span>
      <input
        v-else
        :id="id"
        v-model="d.s3.address"
        type="text"
        class="mono"
        placeholder="minio.home:9000"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>
    <template v-if="d.s3.provider === 'other'">
      <FormRow v-slot="{ id }" label="Connection">
        <select :id="id" v-model="d.s3.connection">
          <option value="https">HTTPS</option>
          <option value="own_certificate">HTTPS with its own certificate</option>
          <option value="http">HTTP</option>
        </select>
      </FormRow>
      <FormRow v-slot="{ id }" label="Region" help="Leave it empty unless your storage asks for one.">
        <input
          :id="id"
          v-model="d.s3.region"
          type="text"
          class="mono"
          placeholder="us-east-1"
          autocomplete="off"
          spellcheck="false"
        />
      </FormRow>
    </template>
    <FormRow v-slot="{ id }" label="Bucket" :plain="!!saved">
      <span v-if="saved" class="mono">{{ d.s3.bucket }}</span>
      <input v-else :id="id" v-model="d.s3.bucket" type="text" class="mono" autocomplete="off" spellcheck="false" />
    </FormRow>
    <FormRow v-slot="{ id }" label="Folder in the bucket" help="Made if it isn't there." :plain="!!saved">
      <span v-if="saved" class="mono">{{ d.s3.folder || 'None' }}</span>
      <input v-else :id="id" v-model="d.s3.folder" type="text" class="mono" autocomplete="off" spellcheck="false" />
    </FormRow>
    <FormRow v-slot="{ id }" label="Access key">
      <input :id="id" v-model="d.s3.access_key_id" type="text" class="mono" autocomplete="off" spellcheck="false" />
    </FormRow>
    <FormRow v-slot="{ id }" label="Secret key">
      <input
        :id="id"
        v-model="d.s3.secret_access_key"
        type="password"
        class="mono"
        :placeholder="secretHint"
        autocomplete="new-password"
      />
    </FormRow>
  </template>

  <template v-else>
    <FormRow v-slot="{ id }" label="Server" :plain="!!saved">
      <span v-if="saved" class="mono">{{ d.ssh.host }}</span>
      <input
        v-else
        :id="id"
        v-model="d.ssh.host"
        type="text"
        class="mono"
        placeholder="nas.example.com or 192.168.1.30"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>
    <FormRow v-slot="{ id }" label="Port" :plain="!!saved">
      <template v-if="saved">{{ d.ssh.port }}</template>
      <input v-else :id="id" v-model="d.ssh.port" type="number" class="narrow" min="1" max="65535" placeholder="22" />
    </FormRow>
    <FormRow v-slot="{ id }" label="User">
      <input
        :id="id"
        v-model="d.ssh.user"
        type="text"
        class="mono"
        placeholder="backup"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>
    <FormRow v-slot="{ id }" label="Folder on that server" :plain="!!saved">
      <span v-if="saved" class="mono">{{ d.ssh.folder }}</span>
      <input
        v-else
        :id="id"
        v-model="d.ssh.folder"
        type="text"
        class="mono"
        placeholder="/srv/backups/tower"
        autocomplete="off"
        spellcheck="false"
      />
    </FormRow>
    <FormRow
      v-slot="{ id }"
      label="Sign in with"
      help="The password is used once to add the key there, then forgotten."
    >
      <select :id="id" v-model="d.signIn">
        <option value="key">This server's key, which I add there</option>
        <option value="password">The user's password, once</option>
      </select>
    </FormRow>
    <FormRow v-if="d.signIn === 'key'" label="Key to add" plain>
      <template v-if="sshKey">
        <pre class="key">{{ sshKey }}</pre>
        <span
          >Add it as a line of <span class="mono">.ssh/authorized_keys</span> in {{ d.ssh.user || 'the user' }}'s home
          folder there. <CopyButton :text="sshKey" link
        /></span>
      </template>
      <span v-else class="grey-text">This server's key can't be shown now.</span>
    </FormRow>
    <FormRow v-else v-slot="{ id }" label="Password">
      <input :id="id" v-model="d.password" type="password" autocomplete="new-password" />
    </FormRow>
  </template>
</template>
