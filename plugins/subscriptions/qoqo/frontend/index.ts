import type { SubscriptionFrontendPlugin } from '../../../../frontend/src/plugins/subscriptionPlugin'

const qoqoPlugin: SubscriptionFrontendPlugin = {
  id: 'qoqo',
  describe: (locale) =>
    locale === 'zh'
      ? '读取本机 QoQo 代理，导入号池积分并同步可用模型'
      : 'Import your local QoQo proxy and list the models its card pool serves',
  waitingHint: (locale) =>
    locale === 'zh'
      ? '正在探测本机 QoQo 引擎与号池余量，请确认 QoQo 已启动且代理已开启。'
      : 'Probing the local QoQo engine and pool balance. Make sure QoQo is running with its proxy enabled.',
  hideEmptyUserCode: true,
}

export default qoqoPlugin
