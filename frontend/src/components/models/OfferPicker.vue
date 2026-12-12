<template>
  <div class="offers">
    <div v-for="group in groups" :key="group.plan" class="ogrp" :data-plan="group.plan">
      <div class="ogh">
        {{ group.label }}
        <span>{{ t('models.chosenCount', { n: group.rows.filter((row) => chosen.includes(row.index)).length }) }}</span>
      </div>
      <div v-for="row in group.rows" :key="row.index" class="orow">
        <label class="orow__check">
          <input
            type="checkbox"
            :checked="chosen.includes(row.index)"
            :data-offer="row.index"
            @change="toggle(row.index, ($event.target as HTMLInputElement).checked)"
          />
        </label>
        <ModelSignature
          class="orow__sig"
          :model="row.offer.name || row.offer.model"
          :base-url="row.offer.baseUrl"
          :api-path="row.offer.apiPath"
          hide-provider
        />
        <small>{{ facts(row.offer) }}</small>
        <!-- May the agent pick this model for a subagent on its own (plan 283)?
             Disabled, and cleared, while the row itself is unticked: an
             authorization on a model nobody adds means nothing. -->
        <label class="orow__sub" :title="t('models.subagentAllowedHint')">
          <input
            type="checkbox"
            :checked="subagents.includes(row.index)"
            :disabled="!chosen.includes(row.index)"
            :data-offer-subagents="row.index"
            :aria-label="t('models.subagentAllowed')"
            @change="toggleSubagent(row.index, ($event.target as HTMLInputElement).checked)"
          />
          <span>{{ t('models.subagentAllowedMark') }}</span>
        </label>
      </div>
      <!-- The vendor could not decide which key, or the account has none: both
           are the person's call, and both belong under the plan they concern. -->
      <div v-if="keyChoice.length > 0 && keyChoiceFor === group.plan" class="okey">
        <CircleAlert class="size-3.5" aria-hidden="true" />
        {{ t('models.keyChoice') }}
        <Select :model-value="keyId" @update:model-value="(next) => emit('update:keyId', String(next))">
          <SelectTrigger class="okey__select" data-testid="models-key-choice">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem v-for="key in keyChoice" :key="key.id" :value="key.id">
              {{ key.name }} ••••{{ key.tail }}
            </SelectItem>
          </SelectContent>
        </Select>
      </div>
      <div v-else-if="needsConsent && keyChoiceFor === group.plan" class="okey">
        <CircleAlert class="size-3.5" aria-hidden="true" />
        {{ t('models.keyConsent') }}
        <Button
          type="button"
          variant="ghost"
          class="forebrain-btn forebrain-btn--ghost ml-auto h-[26px] px-2.5 text-xs"
          data-testid="models-key-consent"
          @click="emit('update:createKey', true)"
        >
          {{ t('models.keyCreate') }}
        </Button>
      </div>
      <div v-if="group.staticList" class="ogh ogh--note">{{ t('models.staticList') }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * What a finished sign-in unlocked (plan 266): one group per plan, one row per
 * model, each row the model's signature so two plans serving the same model name
 * read as two rows rather than one.
 *
 * Which key pays for a plan is the vendor's question, not the page's: a plan
 * whose pool holds several answers 409 with the keys to choose from, an empty
 * pool with a request to create one. Both are drawn under the group they
 * concern, because the choice applies to that plan only.
 */
import { computed } from 'vue'
import { CircleAlert } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@repo/shadcn-vue/components/ui/select'

import ModelSignature from '@/components/models/ModelSignature.vue'
import type { SubscriptionOffer } from '@/lib/api'
import { modalityLabel, supportedModalities } from '@/lib/modelCaps'
import { useI18n } from '@/locales'

const props = withDefaults(
  defineProps<{
    offers: SubscriptionOffer[]
    /** The chosen offers, by their index in `offers`. */
    chosen: number[]
    /** The chosen offers the agent may pick for subagents on its own (283). */
    subagents?: number[]
    /** The keys a plan holds, when the gateway answered that it cannot pick. */
    keyChoice?: { id: string; name: string; tail: string }[]
    /** Which plan asked for a key (the offers' own plan id). */
    keyChoiceFor?: string
    keyId?: string
    /** The account holds no key and a write would have to create one. */
    needsConsent?: boolean
  }>(),
  { keyChoice: () => [], keyChoiceFor: '', keyId: '', needsConsent: false, subagents: () => [] },
)

const emit = defineEmits<{
  'update:chosen': [indices: number[]]
  'update:subagents': [indices: number[]]
  'update:keyId': [id: string]
  'update:createKey': [create: boolean]
}>()

const { t } = useI18n()

interface OfferRow {
  index: number
  offer: SubscriptionOffer
}

/** The offers by plan, in the order the vendor listed them. */
const groups = computed(() => {
  const byPlan = new Map<string, { plan: string; label: string; rows: OfferRow[]; staticList: boolean }>()
  props.offers.forEach((offer, index) => {
    const key = offer.plan || offer.planName || ''
    const group = byPlan.get(key) ?? {
      plan: key,
      label: offer.planName || offer.plan || '',
      rows: [],
      staticList: false,
    }
    group.rows.push({ index, offer })
    group.staticList = group.staticList || offer.fromStaticList
    byPlan.set(key, group)
  })
  return [...byPlan.values()]
})

/** What the vendor says about one model, in the facts a picker shows: the
 *  window it serves, the output budget it answers with, the thinking levels it
 *  offers and the kinds of input the listing declared. A fact the listing said
 *  nothing about is left out rather than guessed. */
function facts(offer: SubscriptionOffer): string {
  const parts: string[] = []
  if (offer.contextWindow) parts.push(window(offer.contextWindow))
  if (offer.maxOutputTokens && offer.maxOutputTokens > 0) parts.push(`out ${window(offer.maxOutputTokens)}`)
  if (offer.efforts && offer.efforts.length) parts.push(offer.efforts.join('/'))
  for (const kind of supportedModalities(offer.modalities)) {
    const label = modalityLabel(kind)
    if (label) parts.push(t(label))
  }
  return parts.join(' ')
}

/** A context window as the console writes it: 1M, 256K, or the number. */
function window(tokens: number): string {
  if (tokens >= 1_000_000) return `${Math.round(tokens / 100_000) / 10}M`
  if (tokens >= 1000) return `${Math.round(tokens / 1000)}K`
  return String(tokens)
}

function toggle(index: number, checked: boolean): void {
  const kept = props.chosen.filter((entry) => entry !== index)
  emit('update:chosen', checked ? [...kept, index].sort((a, b) => a - b) : kept)
  // Unticking the model takes its authorization with it: an authorization on a
  // row nobody adds means nothing (plan 283).
  if (!checked && props.subagents.includes(index)) {
    emit('update:subagents', props.subagents.filter((entry) => entry !== index))
  }
}

function toggleSubagent(index: number, checked: boolean): void {
  const kept = props.subagents.filter((entry) => entry !== index)
  emit('update:subagents', checked ? [...kept, index].sort((a, b) => a - b) : kept)
}
</script>

<style scoped>
.ogrp {
  margin-top: 14px;
  border: 1px solid var(--forebrain-divider);
  border-radius: 10px;
  overflow: hidden;
}
.ogrp:first-child {
  margin-top: 6px;
}
.ogh {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  padding: 0 12px;
  background: var(--forebrain-bg-alt);
  border-bottom: 1px solid var(--forebrain-divider);
  font-size: 12.5px;
  font-weight: 600;
}
.ogh span {
  margin-left: auto;
  font-weight: 400;
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
.ogh--note {
  height: auto;
  padding: 8px 12px;
  border-bottom: 0;
  border-top: 1px solid var(--forebrain-divider);
  font-weight: 400;
  font-size: 12px;
  color: var(--forebrain-muted-text);
}
.orow {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--forebrain-divider);
}
.orow:last-of-type {
  border-bottom: 0;
}
/* The row's two boxes are 15px squares framing its first line: the model's own
   checkbox at the start, the subagent authorization at the end. They sit 3px
   into the row and centre their contents, so the two share one centre line
   instead of each landing where its own box happens to start. */
.orow__check,
.orow__sub {
  display: flex;
  align-items: center;
  padding-top: 3px;
}
.orow__check input {
  width: 15px;
  height: 15px;
  accent-color: var(--forebrain-brand-1);
}
.orow__sub {
  gap: 6px;
  flex: none;
  font-size: 11.5px;
  line-height: 1;
  color: var(--forebrain-muted-text);
  white-space: nowrap;
}
.orow__sub input {
  width: 15px;
  height: 15px;
  margin: 0;
  accent-color: var(--forebrain-brand-1);
}
.orow__sig {
  flex: 1;
  min-width: 0;
}
.orow small {
  font-size: 11.5px;
  color: var(--forebrain-muted-text);
  /* The facts are a line of compact labels, and a narrow pane must wrap them
     rather than push the row's controls off the edge. */
  min-width: 0;
  overflow-wrap: anywhere;
  white-space: normal;
}
.okey {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 12px;
  border-top: 1px solid var(--forebrain-divider);
  font-size: 12.5px;
  color: var(--forebrain-text-2);
}
.okey__select {
  margin-left: auto;
  width: auto;
  height: 28px;
  font-size: 12px;
}
</style>
