<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'

import { api, message, must } from '@/api/client'
import type { RecoverySheet } from '@/api/types'
import { providers, secretWhere } from '@/destinations/words'
import { close } from '@/dialogs'
import DialogBox from '@/pieces/DialogBox.vue'
import { shellWord } from '@/shell'
import { dayYear } from '@/text/dates'
import { list } from '@/text/numbers'

const { id, name } = defineProps<{ id: string; name: string }>()
const secret = ref(false)
const sheet = shallowRef<RecoverySheet>()
const error = ref('')

watch(
  secret,
  async (now) => {
    try {
      const params = { path: { id }, query: { secret: now } }
      const answer = must(await api.POST('/v1/destinations/{id}/recovery-sheet', { params }))
      if (now === secret.value) sheet.value = answer
    } catch (err) {
      error.value = message(err)
    }
  },
  { immediate: true },
)

const facts = computed<[string, string][]>(() => {
  const { disk, s3, ssh } = sheet.value!.destination
  if (disk) {
    const what = disk.usb ? 'USB disk' : 'Disk or pool of the server'
    return [
      ['Kind', disk.label ? `${what}, ${disk.label}` : what],
      ['Folder', disk.folder],
      ...(disk.file_system
        ? ([['Note', `It is formatted ${disk.file_system.toUpperCase()}. A Linux computer can read it.`]] as [string, string][])
        : []),
    ]
  }
  if (s3) {
    return [
      ['Kind', s3.provider === 'other' ? 'S3 storage' : `S3 storage, ${providers[s3.provider]}`],
      ['Address', s3.address],
      ['Bucket', s3.bucket],
      ['Folder', s3.folder],
      ...(s3.region ? ([['Region', s3.region]] as [string, string][]) : []),
      ['Access key', s3.access_key_id],
    ]
  }
  return ssh
    ? [
        ['Kind', 'A server over SSH'],
        ['Server', `${ssh.host}, port ${ssh.port}`],
        ['User', ssh.user],
        ['Folder', ssh.folder],
      ]
    : []
})
const held = computed(
  () =>
    list(sheet.value!.backups.map((b) => (b.copied_from ? `${b.name} (copied from ${b.copied_from})` : b.name))) ||
    'None yet',
)
const commands = computed(() => {
  const { destination: d, repository, tag } = sheet.value!
  const repo = shellWord(repository)
  const env = d.s3
    ? `export AWS_ACCESS_KEY_ID=${shellWord(d.s3.access_key_id)}\nexport AWS_SECRET_ACCESS_KEY=(the secret key above)\n`
    : ''
  return `${env}restic -r ${repo} snapshots\nrestic -r ${repo} restore latest --tag ${tag} --target ./restored`
})
const print = () => window.print()
</script>

<template>
  <DialogBox :title="`Recovery Sheet: ${name}`">
    <p v-if="error" class="red-text" role="alert">{{ error }}</p>
    <template v-else-if="sheet">
      <p v-if="sheet.destination.s3">
        <label class="tick"><input v-model="secret" type="checkbox" /> Include the secret key</label>
      </p>
      <div class="paper">
        <h3>Backup recovery sheet</h3>
        <div>
          Server <b>{{ sheet.server }}</b> · {{ name }} · printed {{ dayYear(sheet.printed ?? new Date()) }}
        </div>
        <div class="warnline">
          Keep this page somewhere safe, away from the server. Anyone who has it can read your backups.
        </div>
        <h4>Where the backups are</h4>
        <table>
          <tbody>
            <tr v-for="[k, v] in facts" :key="k">
              <td>{{ k }}</td>
              <td>{{ v }}</td>
            </tr>
            <tr v-if="sheet.destination.s3">
              <td>Secret key</td>
              <td>
                {{ sheet.secret_access_key
                }}<template v-if="!secret"
                  ><br />{{ secretWhere(sheet.destination.s3.provider) }} Write it here: __________________</template
                >
              </td>
            </tr>
            <tr>
              <td>Backups</td>
              <td>{{ held }}</td>
            </tr>
          </tbody>
        </table>
        <h4>Recovery key</h4>
        <div class="pkey">{{ sheet.recovery_key }}</div>
        <div>Without this key nobody can read these backups, including you.</div>
        <h4>On an Unraid server</h4>
        <ol>
          <li>Install this plugin from Apps.</li>
          <li>Under Destinations, choose <b>Connect to Existing Backups</b> and fill in what is above.</li>
          <li>Under Restore, get back this server's settings first, then shares and containers.</li>
        </ol>
        <h4>On any computer</h4>
        <div>The backups are a restic repository. Install restic (restic.net), then:</div>
        <pre>{{ commands }}</pre>
        <div>
          restic asks for the recovery key. <code>snapshots</code> lists what is stored: each container, each folder and
          this server's settings is a snapshot of its own, with its date, its paths and the tag of its backup job.
          <code>restore</code> gets one back: put its ID in place of <code>latest</code>.
        </div>
      </div>
    </template>
    <p v-else><i class="fa fa-circle-o-notch fa-spin" aria-hidden="true" /> Loading</p>
    <template #buttons>
      <button type="button" :disabled="!sheet" @click="print">Print</button>
      <button type="button" @click="close">Close</button>
    </template>
  </DialogBox>
</template>
