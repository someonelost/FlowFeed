import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from './stores/auth'
import { useUIStore } from './stores/ui'

const feed = () => import('./views/FeedView.vue')
export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', name: 'feed', component: feed },
    { path: '/latest', name: 'latest', component: feed },
    { path: '/following', name: 'following', component: feed, meta: { auth: true } },
    { path: '/hot', name: 'hot', component: feed },
    { path: '/favorites', name: 'favorites', component: feed, meta: { auth: true } },
    { path: '/users/:id', name: 'profile', component: () => import('./views/ProfileView.vue') },
    { path: '/publish', name: 'publish', component: () => import('./views/UploadView.vue'), meta: { auth: true } },
    { path: '/notifications', name: 'notifications', component: () => import('./views/NotificationsView.vue'), meta: { auth: true } },
    { path: '/settings', name: 'settings', component: () => import('./views/SettingsView.vue'), meta: { auth: true } },
    { path: '/search', name: 'search', component: () => import('./views/SearchView.vue') },
    { path: '/messages/:id?', name: 'messages', component: () => import('./views/MessagesView.vue'), meta: { auth: true } },
    { path: '/:pathMatch(.*)*', name: 'not-found', component: () => import('./views/NotFoundView.vue') },
  ],
  scrollBehavior: (_to, _from, saved) => saved ?? { top: 0 },
})

router.beforeEach(async to => {
  const auth = useAuthStore()
  await auth.ensure()
  if (to.meta.auth && !auth.user) {
    useUIStore().authOpen = true
    return { name: 'feed', query: { next: to.fullPath } }
  }
  return true
})
