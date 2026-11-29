// The chat workbench's entry: locale from the editor's language, the
// transport installed before anything can ask the host for it, the app
// mounted with the transport provided for the surfaces that steer sessions
// or ask the trust question.
import { createApp } from 'vue'
import '@/assets/main.css'
import 'vue-stream-markdown/index.css'
import 'vue-stream-markdown/theme.css'
import tip from '@/directives/tip'
import { setLocale } from '@/locales'
import App from './App.vue'
import { installWebviewTransport, TRANSPORT_KEY } from './transport'

const editorLanguage = typeof navigator !== 'undefined' ? navigator.language : ''
setLocale(editorLanguage.toLowerCase().startsWith('zh') ? 'zh' : 'en')

const transport = installWebviewTransport()
// The plugin's locale override arrives with the window frame; empty follows VS Code.
transport.onLocale((locale) => {
  const next = locale.trim()
  if (!next) return
  setLocale(next.toLowerCase().startsWith('zh') ? 'zh' : 'en')
})
const app = createApp(App)
// The shared components name their icon buttons with `v-tip` (plan 071); the
// panel registers the same directive the web app does, or every tip is lost.
app.directive('tip', tip)
app.provide(TRANSPORT_KEY, transport).mount('#app')
