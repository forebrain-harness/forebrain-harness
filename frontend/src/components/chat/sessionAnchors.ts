import type { ChatMessage } from '@/composables/useChatStream'

/**
 * The conversation's anchors (plan 548): every message the person sent
 * themselves, in conversation order — the marks the web thread's rail and
 * prompt list navigate by. The TUI (plan 549) implements the same contract in
 * Go; both read the same `MessageOrigin*` constants the engine writes
 * (pkg/state/message_parts.go).
 *
 * A message the engine or another agent produced on the person's behalf
 * (`peer`, `peer_status`, `process`, `heartbeat`, `cron`) is never an anchor,
 * and neither is an empty message with no attachment: there is no question to
 * jump back to.
 */
export const NON_ANCHOR_ORIGINS = new Set(['peer', 'peer_status', 'process', 'heartbeat', 'cron'])

export interface SessionAnchor {
  /** 1-based position among the anchors, in conversation order. */
  ordinal: number
  /** Stable identity of the message (`anchorKey`). */
  key: string
  /** Index of the anchoring message in the `messages` array it was built from. */
  messageIndex: number
  /** First non-empty line of the prompt, whitespace collapsed, at most 160 chars. */
  title: string
  /** The whole prompt, whitespace collapsed, at most 400 chars. */
  prompt: string
  /** Plain-text excerpt of the turn's last assistant reply, at most 300 chars. */
  reply: string
  attachmentCount: number
}

const TITLE_MAX = 160
const PROMPT_MAX = 400
const REPLY_MAX = 300

/** Every run of whitespace becomes one space and the ends are trimmed. */
export function collapseWhitespace(text: string): string {
  return String(text ?? '').replace(/\s+/g, ' ').trim()
}

function truncate(text: string, max: number): string {
  if (text.length <= max) return text
  return `${text.slice(0, max)}…`
}

/** Whether this message is one of the person's own prompts (the anchor rule). */
export function isAnchorMessage(msg: ChatMessage): boolean {
  if (!msg || msg.role !== 'user') return false
  const origin = String(msg.origin ?? '').trim()
  if (origin && NON_ANCHOR_ORIGINS.has(origin)) return false
  const hasText = String(msg.content ?? '').trim().length > 0
  const hasAttachments = Array.isArray(msg.attachments) && msg.attachments.length > 0
  return hasText || hasAttachments
}

/**
 * The message's identity as an anchor: its own id when the server gave one,
 * else the row it started at (`rowId` may be 0, so it is tested by type), else
 * its position, which keeps two id-less messages from colliding.
 */
export function anchorKey(msg: ChatMessage, ordinal: number): string {
  const id = String(msg.id ?? '').trim()
  if (id) return id
  if (typeof msg.rowId === 'number' && Number.isFinite(msg.rowId)) return `row-${msg.rowId}`
  return `anchor-${ordinal}`
}

/** A prompt's title: its first non-empty line, collapsed, at most 160 chars. */
function titleOf(content: string): string {
  const line = String(content ?? '')
    .split(/\r?\n/)
    .map((part) => collapseWhitespace(part))
    .find((part) => part.length > 0)
  return truncate(line ?? '', TITLE_MAX)
}

/** Removes the line-leading markdown a plain-text excerpt does not carry. */
function stripLinePrefix(line: string): string {
  return line.replace(/^\s*(?:(?:#{1,6}|>|[-*+]|\d+[.)])\s*)+/, '')
}

/**
 * The reply as a plain-text excerpt: fenced code markers (with their language
 * tags) dropped, line-leading `#`/`>`/list markers stripped, inline backticks
 * and `**`/`*` emphasis removed, links reduced to their text, whitespace
 * collapsed, at most 300 chars. Pure and idempotent — the cache below relies on
 * running it once per message object.
 */
export function plainReplySnippet(text: string): string {
  const withoutFences = String(text ?? '')
    .split(/\r?\n/)
    .filter((line) => !/^\s*```/.test(line))
    .map(stripLinePrefix)
    .join('\n')
  const plain = withoutFences
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/`/g, '')
    .replace(/\*\*/g, '')
    .replace(/\*/g, '')
  return truncate(collapseWhitespace(plain), REPLY_MAX)
}

/**
 * The text a reply excerpt is taken from: the message's own prose, or — when
 * the turn spoke only through its timeline — its assistant blocks' text.
 */
function replySourceOf(msg: ChatMessage): string {
  const content = String(msg.content ?? '')
  if (content.trim()) return content
  const parts: string[] = []
  for (const block of msg.blocks ?? []) {
    if (block.kind !== 'assistant') continue
    const text = String(block.text ?? '')
    if (text.trim()) parts.push(text)
  }
  return parts.join('\n')
}

// Streaming replaces the changed message with a new object on every delta
// (`updateMessageById` spreads `{...message, content, blocks}`), while every
// settled message keeps its identity. Keying by object identity means the
// cleanup regexes run once per message, not once per token of the whole thread.
const replySnippetCache = new WeakMap<ChatMessage, string>()

function cachedReplySnippet(msg: ChatMessage): string {
  const cached = replySnippetCache.get(msg)
  if (cached !== undefined) return cached
  const snippet = plainReplySnippet(replySourceOf(msg))
  replySnippetCache.set(msg, snippet)
  return snippet
}

/**
 * The conversation's anchors in one pass: each anchoring message becomes an
 * entry, and its reply is the last assistant message with words between it and
 * the next anchor — the last answer of that turn, never a later one's.
 */
export function sessionAnchorsOf(messages: ChatMessage[]): SessionAnchor[] {
  const anchors: SessionAnchor[] = []
  let lastWithContent: ChatMessage | null = null
  let lastAssistant: ChatMessage | null = null

  const settleReply = () => {
    const current = anchors[anchors.length - 1]
    if (!current) return
    const source = lastWithContent ?? lastAssistant
    current.reply = source ? cachedReplySnippet(source) : ''
  }

  for (let index = 0; index < messages.length; index += 1) {
    const msg = messages[index]
    if (!msg) continue
    if (isAnchorMessage(msg)) {
      settleReply()
      const ordinal = anchors.length + 1
      const content = String(msg.content ?? '')
      anchors.push({
        ordinal,
        key: anchorKey(msg, ordinal),
        messageIndex: index,
        title: titleOf(content),
        prompt: truncate(collapseWhitespace(content), PROMPT_MAX),
        reply: '',
        attachmentCount: Array.isArray(msg.attachments) ? msg.attachments.length : 0,
      })
      lastWithContent = null
      lastAssistant = null
      continue
    }
    if (!anchors.length || msg.role !== 'assistant') continue
    lastAssistant = msg
    if (String(msg.content ?? '').trim()) lastWithContent = msg
  }
  settleReply()
  return anchors
}

/**
 * Which anchor the reading line sits nearest past: the last anchor whose top
 * is at or above the line. A line above the first anchor (or an empty list of
 * tops that are all below) reads as the first one; no anchors reads as -1.
 */
export function activeAnchorIndex(anchorTops: number[], readingLine: number): number {
  if (!anchorTops.length) return -1
  let active = 0
  for (let i = 0; i < anchorTops.length; i += 1) {
    if (anchorTops[i] <= readingLine) active = i
  }
  return active
}
