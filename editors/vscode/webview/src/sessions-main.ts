// The Sessions view's entry: same locale and transport rules as the chat
// app — one acquireVsCodeApi, installed before anything asks the host.
import { createApp } from 'vue'
import '@/assets/main.css'
import 'vue-stream-markdown/index.css'
import 'vue-stream-markdown/theme.css'
import tip from '@/directives/tip'
import { setLocale } from '@/locales'
import SessionsApp from './SessionsApp.vue'
import { installWebviewTransport, TRANSPORT_KEY } from './transport'

const editorLanguage = typeof navigator !== 'undefined' ? navigator.language : ''
setLocale(editorLanguage.toLowerCase().startsWith('zh') ? 'zh' : 'en')

const transport = installWebviewTransport()
transport.onLocale((locale) => {
  const next = locale.trim()
  if (!next) return
  setLocale(next.toLowerCase().startsWith('zh') ? 'zh' : 'en')
})
const app = createApp(SessionsApp)
app.directive('tip', tip)
app.provide(TRANSPORT_KEY, transport).mount('#app')
