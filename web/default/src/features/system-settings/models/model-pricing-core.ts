/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import * as z from 'zod'

import { combineBillingExpr } from '@/features/pricing/lib/billing-expr'

import { safeJsonParse } from '../utils/json-parser'
import { formatPricingNumber } from './pricing-format'

type ModelPricingSchemaOptions = {
  existingNames?: ReadonlySet<string>
  originalName?: string
}

export const createModelPricingSchema = (
  t: (key: string) => string,
  options?: ModelPricingSchemaOptions
) =>
  z.object({
    name: z
      .string()
      .trim()
      .min(1, t('Model name is required'))
      .refine(
        (value) => {
          const trimmed = value.trim()
          if (!options?.existingNames) return true
          if (options.originalName && trimmed === options.originalName) {
            return true
          }
          return !options.existingNames.has(trimmed)
        },
        {
          message: t('Model name already exists'),
        }
      ),
    price: z.string().optional(),
    ratio: z.string().optional(),
    cacheRatio: z.string().optional(),
    createCacheRatio: z.string().optional(),
    completionRatio: z.string().optional(),
    imageRatio: z.string().optional(),
    audioRatio: z.string().optional(),
    audioCompletionRatio: z.string().optional(),
    dailyRequestLimit: z
      .string()
      .refine((value) => value === '' || /^\d+$/.test(value), {
        message: t('Daily request limit must be a non-negative integer'),
      })
      .optional(),
  })

export type ModelPricingFormValues = z.infer<
  ReturnType<typeof createModelPricingSchema>
>

export type PricingMode = 'per-token' | 'per-request' | 'tiered_expr'

export type LaneKey =
  | 'completion'
  | 'cache'
  | 'createCache'
  | 'image'
  | 'audioInput'
  | 'audioOutput'

export type ModelRatioData = {
  name: string
  price?: string
  ratio?: string
  cacheRatio?: string
  createCacheRatio?: string
  completionRatio?: string
  imageRatio?: string
  audioRatio?: string
  audioCompletionRatio?: string
  billingMode?: PricingMode
  billingExpr?: string
  requestRuleExpr?: string
  dailyRequestLimit?: string
}

export type PreviewRow = {
  key: string
  label: string
  value: string
  multiline?: boolean
}

export const numericDraftRegex = /^(\d+(\.\d*)?|\.\d*)?$/

export const EMPTY_LANE_PRICES: Record<LaneKey, string> = {
  completion: '',
  cache: '',
  createCache: '',
  image: '',
  audioInput: '',
  audioOutput: '',
}

export const EMPTY_LANE_ENABLED: Record<LaneKey, boolean> = {
  completion: false,
  cache: false,
  createCache: false,
  image: false,
  audioInput: false,
  audioOutput: false,
}

export const ratioFieldByLane: Record<LaneKey, keyof ModelPricingFormValues> = {
  completion: 'completionRatio',
  cache: 'cacheRatio',
  createCache: 'createCacheRatio',
  image: 'imageRatio',
  audioInput: 'audioRatio',
  audioOutput: 'audioCompletionRatio',
}

export const laneConfigs: Array<{
  key: LaneKey
  titleKey: string
  descriptionKey: string
  placeholder: string
}> = [
  {
    key: 'completion',
    titleKey: 'Completion price',
    descriptionKey: 'Output token price for generated tokens.',
    placeholder: '15',
  },
  {
    key: 'cache',
    titleKey: 'Cache read price',
    descriptionKey: 'Token price for cache reads.',
    placeholder: '0.3',
  },
  {
    key: 'createCache',
    titleKey: 'Cache write price',
    descriptionKey: 'Token price for creating cache entries.',
    placeholder: '3.75',
  },
  {
    key: 'image',
    titleKey: 'Image input price',
    descriptionKey: 'Token price for image input.',
    placeholder: '2.5',
  },
  {
    key: 'audioInput',
    titleKey: 'Audio input price',
    descriptionKey: 'Token price for audio input.',
    placeholder: '3.81',
  },
  {
    key: 'audioOutput',
    titleKey: 'Audio output price',
    descriptionKey: 'Token price for audio output.',
    placeholder: '15.11',
  },
]

export function hasValue(value: unknown): boolean {
  return (
    value !== '' && value !== null && value !== undefined && value !== false
  )
}

export function toNumberOrNull(value: unknown): number | null {
  if (!hasValue(value) && value !== 0) return null
  const num = Number(value)
  return Number.isFinite(num) ? num : null
}

function ratioToBasePrice(ratio: unknown): string {
  const num = toNumberOrNull(ratio)
  if (num === null) return ''
  return formatPricingNumber(num * 2)
}

function deriveLanePrice(
  ratio: unknown,
  denominator: unknown,
  fallback = ''
): string {
  const ratioNumber = toNumberOrNull(ratio)
  const denominatorNumber = toNumberOrNull(denominator)
  if (ratioNumber === null || denominatorNumber === null) return fallback
  return formatPricingNumber(ratioNumber * denominatorNumber)
}

export function createInitialLaneState(data?: ModelRatioData | null) {
  if (!data) {
    return {
      promptPrice: '',
      prices: { ...EMPTY_LANE_PRICES },
      enabled: { ...EMPTY_LANE_ENABLED },
    }
  }

  const promptPrice = ratioToBasePrice(data.ratio)
  const audioInputPrice = deriveLanePrice(data.audioRatio, promptPrice)
  const prices: Record<LaneKey, string> = {
    completion: deriveLanePrice(data.completionRatio, promptPrice),
    cache: deriveLanePrice(data.cacheRatio, promptPrice),
    createCache: deriveLanePrice(data.createCacheRatio, promptPrice),
    image: deriveLanePrice(data.imageRatio, promptPrice),
    audioInput: audioInputPrice,
    audioOutput: deriveLanePrice(data.audioCompletionRatio, audioInputPrice),
  }

  return {
    promptPrice,
    prices,
    enabled: {
      completion: hasValue(data.completionRatio),
      cache: hasValue(data.cacheRatio),
      createCache: hasValue(data.createCacheRatio),
      image: hasValue(data.imageRatio),
      audioInput: hasValue(data.audioRatio),
      audioOutput: hasValue(data.audioCompletionRatio),
    },
  }
}

export function buildPreviewRows(
  values: ModelPricingFormValues,
  mode: PricingMode,
  billingExpr: string,
  requestRuleExpr: string,
  promptPrice: string,
  lanePrices: Record<LaneKey, string>,
  laneEnabled: Record<LaneKey, boolean>,
  t: (key: string) => string,
  originalName?: string
): PreviewRow[] {
  const trimmedName = (values.name ?? '').trim()
  const renameRows: PreviewRow[] =
    originalName && trimmedName !== '' && trimmedName !== originalName
      ? [
          {
            key: 'rename',
            label: t('Rename'),
            value: `${originalName} → ${trimmedName}`,
            multiline: true,
          },
        ]
      : []

  if (mode === 'tiered_expr') {
    const effectiveExpr = combineBillingExpr(billingExpr, requestRuleExpr)
    return [
      ...renameRows,
      { key: 'mode', label: 'BillingMode', value: 'tiered_expr' },
      {
        key: 'expr',
        label: t('Expression'),
        value: effectiveExpr || t('Empty'),
        multiline: true,
      },
    ]
  }

  if (mode === 'per-request') {
    return [
      ...renameRows,
      {
        key: 'price',
        label: 'ModelPrice',
        value: values.price || t('Empty'),
      },
    ]
  }

  return [
    ...renameRows,
    {
      key: 'inputPrice',
      label: t('Input price'),
      value: promptPrice ? `$${promptPrice}` : t('Empty'),
    },
    {
      key: 'completion',
      label: t('Completion price'),
      value:
        laneEnabled.completion && lanePrices.completion
          ? `$${lanePrices.completion}`
          : t('Empty'),
    },
    {
      key: 'cache',
      label: t('Cache read price'),
      value:
        laneEnabled.cache && lanePrices.cache
          ? `$${lanePrices.cache}`
          : t('Empty'),
    },
    {
      key: 'createCache',
      label: t('Cache write price'),
      value:
        laneEnabled.createCache && lanePrices.createCache
          ? `$${lanePrices.createCache}`
          : t('Empty'),
    },
    {
      key: 'image',
      label: t('Image input price'),
      value:
        laneEnabled.image && lanePrices.image
          ? `$${lanePrices.image}`
          : t('Empty'),
    },
    {
      key: 'audio',
      label: t('Audio input price'),
      value:
        laneEnabled.audioInput && lanePrices.audioInput
          ? `$${lanePrices.audioInput}`
          : t('Empty'),
    },
    {
      key: 'audioCompletion',
      label: t('Audio output price'),
      value:
        laneEnabled.audioOutput && lanePrices.audioOutput
          ? `$${lanePrices.audioOutput}`
          : t('Empty'),
    },
  ]
}

export type ModelPricingSerializedMaps = {
  modelPrice: string
  modelRatio: string
  cacheRatio: string
  createCacheRatio: string
  completionRatio: string
  imageRatio: string
  audioRatio: string
  audioCompletionRatio: string
  billingMode: string
  billingExpr: string
  dailyRequestLimits: string
}

export type ApplyModelPricingOptions = {
  previousName?: string
  additionalTargetNames?: string[]
}

export function applyModelPricingUpdate(
  maps: ModelPricingSerializedMaps,
  data: ModelRatioData,
  options?: ApplyModelPricingOptions
): ModelPricingSerializedMaps {
  const priceMap = safeJsonParse<Record<string, number>>(maps.modelPrice, {
    fallback: {},
    silent: true,
  })
  const ratioMap = safeJsonParse<Record<string, number>>(maps.modelRatio, {
    fallback: {},
    silent: true,
  })
  const cacheMap = safeJsonParse<Record<string, number>>(maps.cacheRatio, {
    fallback: {},
    silent: true,
  })
  const createCacheMap = safeJsonParse<Record<string, number>>(
    maps.createCacheRatio,
    { fallback: {}, silent: true }
  )
  const completionMap = safeJsonParse<Record<string, number>>(
    maps.completionRatio,
    { fallback: {}, silent: true }
  )
  const imageMap = safeJsonParse<Record<string, number>>(maps.imageRatio, {
    fallback: {},
    silent: true,
  })
  const audioMap = safeJsonParse<Record<string, number>>(maps.audioRatio, {
    fallback: {},
    silent: true,
  })
  const audioCompletionMap = safeJsonParse<Record<string, number>>(
    maps.audioCompletionRatio,
    { fallback: {}, silent: true }
  )
  const billingModeMap = safeJsonParse<Record<string, string>>(
    maps.billingMode,
    { fallback: {}, silent: true }
  )
  const billingExprMap = safeJsonParse<Record<string, string>>(
    maps.billingExpr,
    { fallback: {}, silent: true }
  )
  const dailyRequestLimitMap = safeJsonParse<Record<string, number>>(
    maps.dailyRequestLimits,
    { fallback: {}, silent: true }
  )

  const setIfPresent = (
    target: Record<string, number>,
    name: string,
    value: string | undefined
  ) => {
    if (!value || value === '') return
    const parsed = Number.parseFloat(value)
    if (Number.isFinite(parsed)) target[name] = parsed
  }

  const clearModelEntries = (name: string, removeDailyLimit: boolean) => {
    delete priceMap[name]
    delete ratioMap[name]
    delete cacheMap[name]
    delete createCacheMap[name]
    delete completionMap[name]
    delete imageMap[name]
    delete audioMap[name]
    delete audioCompletionMap[name]
    delete billingModeMap[name]
    delete billingExprMap[name]
    if (removeDailyLimit) {
      delete dailyRequestLimitMap[name]
    }
  }

  const writeModelEntries = (name: string, includeDailyLimit: boolean) => {
    clearModelEntries(name, includeDailyLimit)

    if (data.billingMode === 'tiered_expr') {
      const combined = combineBillingExpr(
        data.billingExpr || '',
        data.requestRuleExpr || ''
      )
      if (combined) {
        billingModeMap[name] = 'tiered_expr'
        billingExprMap[name] = combined
      }
      // Always serialize ratio/price values for tiered_expr models so they
      // serve as fallback during multi-instance sync delays. The backend's
      // ModelPriceHelper checks billing_mode first, so these values are
      // only consulted when billing_setting hasn't propagated yet.
      setIfPresent(priceMap, name, data.price)
      setIfPresent(ratioMap, name, data.ratio)
      setIfPresent(cacheMap, name, data.cacheRatio)
      setIfPresent(createCacheMap, name, data.createCacheRatio)
      setIfPresent(completionMap, name, data.completionRatio)
      setIfPresent(imageMap, name, data.imageRatio)
      setIfPresent(audioMap, name, data.audioRatio)
      setIfPresent(audioCompletionMap, name, data.audioCompletionRatio)
    } else if (data.price && data.price !== '') {
      setIfPresent(priceMap, name, data.price)
    } else {
      setIfPresent(ratioMap, name, data.ratio)
      setIfPresent(cacheMap, name, data.cacheRatio)
      setIfPresent(createCacheMap, name, data.createCacheRatio)
      setIfPresent(completionMap, name, data.completionRatio)
      setIfPresent(imageMap, name, data.imageRatio)
      setIfPresent(audioMap, name, data.audioRatio)
      setIfPresent(audioCompletionMap, name, data.audioCompletionRatio)
    }

    if (includeDailyLimit) {
      const dailyLimit = Number(data.dailyRequestLimit || 0)
      if (Number.isInteger(dailyLimit) && dailyLimit > 0) {
        dailyRequestLimitMap[name] = dailyLimit
      }
    }
  }

  const previousName = options?.previousName
  if (previousName && previousName !== data.name) {
    clearModelEntries(previousName, true)
  }

  writeModelEntries(data.name, true)

  for (const targetName of options?.additionalTargetNames ?? []) {
    if (targetName === data.name || targetName === previousName) continue
    writeModelEntries(targetName, false)
  }

  return {
    modelPrice: JSON.stringify(priceMap, null, 2),
    modelRatio: JSON.stringify(ratioMap, null, 2),
    cacheRatio: JSON.stringify(cacheMap, null, 2),
    createCacheRatio: JSON.stringify(createCacheMap, null, 2),
    completionRatio: JSON.stringify(completionMap, null, 2),
    imageRatio: JSON.stringify(imageMap, null, 2),
    audioRatio: JSON.stringify(audioMap, null, 2),
    audioCompletionRatio: JSON.stringify(audioCompletionMap, null, 2),
    billingMode: JSON.stringify(billingModeMap, null, 2),
    billingExpr: JSON.stringify(billingExprMap, null, 2),
    dailyRequestLimits: JSON.stringify(dailyRequestLimitMap, null, 2),
  }
}
