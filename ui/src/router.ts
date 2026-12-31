import { createRouter, createWebHashHistory, type RouteRecordRaw } from 'vue-router'

import ActivityTab from './activity/ActivityTab.vue'
import BackupPage from './backups/BackupPage.vue'
import BackupsTab from './backups/BackupsTab.vue'
import CopyPage from './backups/CopyPage.vue'
import AddDestination from './destinations/AddDestination.vue'
import DestinationPage from './destinations/DestinationPage.vue'
import DestinationsTab from './destinations/DestinationsTab.vue'
import OverviewTab from './overview/OverviewTab.vue'
import RestoreTab from './restore/RestoreTab.vue'
import SettingsTab from './settings/SettingsTab.vue'

export const tabs = [
  { name: 'overview', title: 'Overview', icon: 'tachometer' },
  { name: 'backups', title: 'Backups', icon: 'history' },
  { name: 'destinations', title: 'Destinations', icon: 'hdd-o' },
  { name: 'restore', title: 'Restore', icon: 'undo' },
  { name: 'activity', title: 'Activity', icon: 'list' },
  { name: 'settings', title: 'Settings', icon: 'cog' },
]

const routes: RouteRecordRaw[] = [
  { path: '/overview', name: 'overview', component: OverviewTab },
  { path: '/backups', name: 'backups', component: BackupsTab },
  { path: '/backups/job/:id', name: 'backup', component: BackupPage, props: true },
  { path: '/backups/copy/:id', name: 'copy', component: CopyPage, props: true },
  { path: '/destinations', name: 'destinations', component: DestinationsTab },
  { path: '/destinations/new', name: 'add-destination', component: AddDestination, props: { connect: false } },
  { path: '/destinations/connect', name: 'connect-destination', component: AddDestination, props: { connect: true } },
  { path: '/destinations/view/:id', name: 'destination', component: DestinationPage, props: true },
  { path: '/restore', name: 'restore', component: RestoreTab },
  { path: '/activity', name: 'activity', component: ActivityTab },
  { path: '/settings', name: 'settings', component: SettingsTab },
  { path: '/:rest(.*)*', redirect: { name: 'overview' } },
]

export const router = createRouter({
  // The webGui owns the path.
  history: createWebHashHistory(),
  routes,
  scrollBehavior: (to, _from, saved) =>
    saved ?? (to.query.at ? { el: `#${CSS.escape(String(to.query.at))}`, top: innerHeight / 3 } : { top: 0 }),
})
