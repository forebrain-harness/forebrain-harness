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
 *
 * `kind` is the modality's own name — the spelling a models.json row and a
 * vendor listing use, and the key the listing's own modality answers travel
 * under. It is what a surface reads to learn what a listing said.
 */
export const MODEL_CAPABILITIES = [
  { key: 'images', kind: 'image', label: 'models.capsImage', option: 'supportsImages' },
  { key: 'pdf', kind: 'pdf', label: 'models.capsPdf', option: 'supportsPdf' },
  { key: 'video', kind: 'video', label: 'models.capsVideo', option: 'supportsVideo' },
  { key: 'audio', kind: 'audio', label: 'models.capsAudio', option: 'supportsAudio' },
] as const

/** One input modality's name: `images`, `pdf`, `video` or `audio`. */
export type ModelCapabilityKey = (typeof MODEL_CAPABILITIES)[number]['key']

/** One modality's own name: `image`, `pdf`, `video` or `audio`. */
export type ModelModality = (typeof MODEL_CAPABILITIES)[number]['kind']

/** One modality's label key: the capability table's own wording. */
export type ModelCapabilityLabel = (typeof MODEL_CAPABILITIES)[number]['label']

/**
 * The kinds a listing's own modality answers name as supported, in the one
 * order every surface lists them. A kind the listing said nothing about is not
 * among them: "no" is an answer only a listing can give, so an absent kind
 * must never read as one.
 */
export function supportedModalities(
  answers: { kind: string; supported: boolean }[] | undefined,
): ModelModality[] {
  const named = new Set((answers ?? []).filter((entry) => entry.supported).map((entry) => entry.kind))
  return MODEL_CAPABILITIES.filter((capability) => named.has(capability.kind)).map((capability) => capability.kind)
}

/** The label a modality reads under: the capability table's own wording. */
export function modalityLabel(kind: string): ModelCapabilityLabel | '' {
  return MODEL_CAPABILITIES.find((capability) => capability.kind === kind)?.label ?? ''
}