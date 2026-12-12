import type { SubscriptionFrontendPlugin } from '../../../../frontend/src/plugins/subscriptionPlugin'

const zcodePlugin: SubscriptionFrontendPlugin = {
  id: 'zcode',
  describe: (locale) =>
    locale === 'zh'
      ? '登录智谱 ZCode 账号，使用 GLM Coding Plan 的模型额度'
      : 'Sign in to your ZCode account and use the GLM Coding Plan allowance',
  waitingHint: (locale) =>
    locale === 'zh'
      ? '请在浏览器里打开 ZCode 的登录页并确认授权，完成后这里会自动继续。'
      : "Open ZCode's own sign-in page in your browser and approve it; this continues on its own.",
  hideEmptyUserCode: true,
}

export default zcodePlugin
