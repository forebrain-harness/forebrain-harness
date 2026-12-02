/**
 * The input modalities a model row can carry, in the one order every surface
 * lists them: the model page's four 「支持的输入」 boxes and the conversation's
 * model menu, whose rows mark every kind the catalog says the model takes.
 *
 * `label` is the capability's own wording (`models.caps*`), so 「图片」 / 「PDF」
 * / 「视频」 / 「音频」 read the same wherever they appear — the menu draws the
 * same four words the form does, never a second spelling of them.
 *
 * `option` is the field a session model option carries the same fact under
 * (`SessionModelOption`): the catalog's answer, one name per surface rather
 * than a fourth table of it.
 */
export const MODEL_CAPABILITIES = [
  { key: 'images', label: 'models.capsImage', option: 'supportsImages' },
  { key: 'pdf', label: 'models.capsPdf', option: 'supportsPdf' },
  { key: 'video', label: 'models.capsVideo', option: 'supportsVideo' },
  { key: 'audio', label: 'models.capsAudio', option: 'supportsAudio' },
] as const

/** One input modality's name: `images`, `pdf`, `video` or `audio`. */
export type ModelCapabilityKey = (typeof MODEL_CAPABILITIES)[number]['key']