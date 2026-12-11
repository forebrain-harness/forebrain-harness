import type { SubscriptionFrontendPlugin } from '../../../../frontend/src/plugins/subscriptionPlugin'

const qkeyPlugin: SubscriptionFrontendPlugin = {
  id: 'qkey',
  describe: (locale) =>
    locale === 'zh'
      ? '读取本机 QKey 已保存的凭证，导入中转积分并同步可用模型'
      : 'Import the credential your local QKey install holds and list the models the relay serves',
  waitingHint: (locale) =>
    locale === 'zh'
      ? '正在读取本机 QKey 凭证，macOS 上系统会询问是否允许读取钥匙串，请选择“始终允许”。'
      : 'Reading the credential from your local QKey install. macOS asks whether the keychain may be read; choose "Always Allow".',
  hideEmptyUserCode: true,
}

export default qkeyPlugin
