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
import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import {
  EMPTY_LANE_ENABLED,
  EMPTY_LANE_PRICES,
  applyModelPricingUpdate,
  buildPreviewRows,
  createModelPricingSchema,
  type ModelPricingSerializedMaps,
} from './model-pricing-core'

const identityT = (key: string) => key

function createSerializedMaps(
  overrides: Partial<ModelPricingSerializedMaps> = {}
): ModelPricingSerializedMaps {
  return {
    modelPrice: '{}',
    modelRatio: '{}',
    cacheRatio: '{}',
    createCacheRatio: '{}',
    completionRatio: '{}',
    imageRatio: '{}',
    audioRatio: '{}',
    audioCompletionRatio: '{}',
    billingMode: '{}',
    billingExpr: '{}',
    dailyRequestLimits: '{}',
    ...overrides,
  }
}

describe('createModelPricingSchema', () => {
  test('rejects empty and whitespace-only model names', () => {
    const schema = createModelPricingSchema(identityT)

    assert.equal(schema.safeParse({ name: '' }).success, false)
    assert.equal(schema.safeParse({ name: '   ' }).success, false)
  })

  test('rejects duplicate model names when adding or renaming', () => {
    const existingNames = new Set(['[按量]deepseek-v4-pro', '[按量]glm-5.2'])

    const addSchema = createModelPricingSchema(identityT, { existingNames })
    const duplicateAdd = addSchema.safeParse({ name: ' [按量]glm-5.2 ' })
    assert.equal(duplicateAdd.success, false)
    assert.equal(
      duplicateAdd.error?.issues[0]?.message,
      'Model name already exists'
    )

    const editSchema = createModelPricingSchema(identityT, {
      existingNames,
      originalName: '[按量]deepseek-v4-pro',
    })
    const duplicateRename = editSchema.safeParse({ name: '[按量]glm-5.2' })
    assert.equal(duplicateRename.success, false)
    assert.equal(
      duplicateRename.error?.issues[0]?.message,
      'Model name already exists'
    )

    const sameName = editSchema.safeParse({ name: ' [按量]deepseek-v4-pro ' })
    assert.equal(sameName.success, true)
    assert.equal(sameName.data?.name, '[按量]deepseek-v4-pro')

    const uniqueRename = editSchema.safeParse({
      name: '[按量]deepseek-v4.1-pro',
    })
    assert.equal(uniqueRename.success, true)
    assert.equal(uniqueRename.data?.name, '[按量]deepseek-v4.1-pro')
  })
})

describe('applyModelPricingUpdate', () => {
  test('renames a per-token model across all ratio and daily limit maps', () => {
    const initialMaps = createSerializedMaps({
      modelRatio: JSON.stringify({ 'old-model': 2.025, 'other-model': 1.5 }),
      completionRatio: JSON.stringify({ 'old-model': 3 }),
      cacheRatio: JSON.stringify({ 'old-model': 0.1 }),
      createCacheRatio: JSON.stringify({ 'old-model': 1.25 }),
      imageRatio: JSON.stringify({ 'old-model': 2 }),
      audioRatio: JSON.stringify({ 'old-model': 4 }),
      audioCompletionRatio: JSON.stringify({ 'old-model': 2 }),
      dailyRequestLimits: JSON.stringify({
        'old-model': 500,
        'other-model': 100,
      }),
    })

    const next = applyModelPricingUpdate(
      initialMaps,
      {
        name: 'new-model',
        billingMode: 'per-token',
        ratio: '2.5',
        completionRatio: '3',
        cacheRatio: '0.1',
        createCacheRatio: '1.25',
        imageRatio: '2',
        audioRatio: '4',
        audioCompletionRatio: '2',
        dailyRequestLimit: '500',
      },
      { previousName: 'old-model' }
    )

    assert.deepEqual(JSON.parse(next.modelRatio), {
      'other-model': 1.5,
      'new-model': 2.5,
    })
    assert.deepEqual(JSON.parse(next.completionRatio), { 'new-model': 3 })
    assert.deepEqual(JSON.parse(next.cacheRatio), { 'new-model': 0.1 })
    assert.deepEqual(JSON.parse(next.createCacheRatio), { 'new-model': 1.25 })
    assert.deepEqual(JSON.parse(next.imageRatio), { 'new-model': 2 })
    assert.deepEqual(JSON.parse(next.audioRatio), { 'new-model': 4 })
    assert.deepEqual(JSON.parse(next.audioCompletionRatio), { 'new-model': 2 })
    assert.deepEqual(JSON.parse(next.dailyRequestLimits), {
      'other-model': 100,
      'new-model': 500,
    })
  })

  test('renames a tiered_expr model including fallback ratios and removes old key', () => {
    const initialMaps = createSerializedMaps({
      modelRatio: JSON.stringify({ 'glm-5.1': 1.5 }),
      completionRatio: JSON.stringify({ 'glm-5.1': 4 }),
      billingMode: JSON.stringify({ 'glm-5.1': 'tiered_expr' }),
      billingExpr: JSON.stringify({
        'glm-5.1': 'tier("base", p * 3 + c * 12)',
      }),
      dailyRequestLimits: JSON.stringify({ 'glm-5.1': 1000 }),
    })

    const next = applyModelPricingUpdate(
      initialMaps,
      {
        name: 'glm-5.1-pro',
        billingMode: 'tiered_expr',
        billingExpr: 'tier("base", p * 4 + c * 16)',
        requestRuleExpr: '',
        ratio: '1.5',
        completionRatio: '4',
        dailyRequestLimit: '1000',
      },
      { previousName: 'glm-5.1' }
    )

    assert.deepEqual(JSON.parse(next.billingMode), {
      'glm-5.1-pro': 'tiered_expr',
    })
    assert.deepEqual(JSON.parse(next.billingExpr), {
      'glm-5.1-pro': 'tier("base", p * 4 + c * 16)',
    })
    assert.deepEqual(JSON.parse(next.modelRatio), { 'glm-5.1-pro': 1.5 })
    assert.deepEqual(JSON.parse(next.completionRatio), { 'glm-5.1-pro': 4 })
    assert.deepEqual(JSON.parse(next.dailyRequestLimits), {
      'glm-5.1-pro': 1000,
    })
  })

  test('batch copy after rename preserves target daily limits and does not resurrect old name', () => {
    const initialMaps = createSerializedMaps({
      modelRatio: JSON.stringify({ 'source-old': 2, 'target-a': 1 }),
      dailyRequestLimits: JSON.stringify({
        'source-old': 300,
        'target-a': 800,
      }),
    })

    const next = applyModelPricingUpdate(
      initialMaps,
      {
        name: 'source-new',
        billingMode: 'per-token',
        ratio: '5',
        completionRatio: '2',
        dailyRequestLimit: '300',
      },
      {
        previousName: 'source-old',
        additionalTargetNames: ['source-old', 'target-a'],
      }
    )

    assert.deepEqual(JSON.parse(next.modelRatio), {
      'source-new': 5,
      'target-a': 5,
    })
    assert.deepEqual(JSON.parse(next.completionRatio), {
      'source-new': 2,
      'target-a': 2,
    })
    assert.deepEqual(JSON.parse(next.dailyRequestLimits), {
      'source-new': 300,
      'target-a': 800,
    })
  })
})

describe('buildPreviewRows', () => {
  test('prepends a rename preview row only when name differs from originalName', () => {
    const renamedRows = buildPreviewRows(
      { name: 'model-v2', price: '0.05' },
      'per-request',
      '',
      '',
      '',
      EMPTY_LANE_PRICES,
      EMPTY_LANE_ENABLED,
      identityT,
      'model-v1'
    )
    assert.equal(renamedRows[0]?.key, 'rename')
    assert.equal(renamedRows[0]?.value, 'model-v1 → model-v2')

    const unchangedRows = buildPreviewRows(
      { name: 'model-v1', price: '0.05' },
      'per-request',
      '',
      '',
      '',
      EMPTY_LANE_PRICES,
      EMPTY_LANE_ENABLED,
      identityT,
      'model-v1'
    )
    assert.equal(
      unchangedRows.some((row) => row.key === 'rename'),
      false
    )
  })
})
