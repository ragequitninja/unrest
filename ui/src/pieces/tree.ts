import type { InjectionKey, Ref } from 'vue'

import type { Folder } from '@/api/types'

export interface Tree {
  // folders are those in each folder opened so far, null while they load.
  folders: Map<string, Folder[] | null>
  load(at: string): void
  path: Ref<string>
  pick(path: string): void
}

export const treeKey: InjectionKey<Tree> = Symbol('tree')
