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
import type { ChangeEvent } from 'react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { formatQuota } from '@/lib/format'

import {
  SettingsFormGridItem,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import type { QuotaFormValues, QuotaInputValue } from './quota-settings-section'

type QuotaProtectionFieldsProps = {
  form: UseFormReturn<QuotaFormValues>
  isPending: boolean
  onNumberChange: (
    onChange: (value: QuotaInputValue) => void
  ) => (event: ChangeEvent<HTMLInputElement>) => void
}

function formatQuotaPreview(value: QuotaInputValue): string {
  return formatQuota(value === '' ? 0 : value)
}

export function QuotaProtectionFields(props: QuotaProtectionFieldsProps) {
  const { t } = useTranslation()

  return (
    <>
      <FormField
        control={props.form.control}
        name='quota_setting.trust_quota'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Trust Quota Bypass Threshold')}</FormLabel>
            <FormControl>
              <Input
                type='number'
                min={0}
                value={field.value ?? ''}
                onChange={props.onNumberChange(field.onChange)}
                name={field.name}
                onBlur={field.onBlur}
                ref={field.ref}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Skip upfront deduction only when balance exceeds this quota; set 0 to enforce atomic pre-consume ({{formattedQuota}})',
                {
                  formattedQuota: formatQuotaPreview(field.value),
                }
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={props.form.control}
        name='quota_setting.default_pre_consume_completion_tokens'
        render={({ field }) => (
          <FormItem>
            <FormLabel>
              {t('Default Completion Tokens to Pre-Consume')}
            </FormLabel>
            <FormControl>
              <Input
                type='number'
                min={0}
                value={field.value ?? ''}
                onChange={props.onNumberChange(field.onChange)}
                name={field.name}
                onBlur={field.onBlur}
                ref={field.ref}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Estimated output tokens pre-consumed (multiplied by completion ratio) when max_tokens is omitted'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={props.form.control}
        name='quota_setting.max_overdraft_quota'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Max Stream Overdraft Buffer')}</FormLabel>
            <FormControl>
              <Input
                type='number'
                min={0}
                value={field.value ?? ''}
                onChange={props.onNumberChange(field.onChange)}
                name={field.name}
                onBlur={field.onBlur}
                ref={field.ref}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Maximum negative balance tolerated before streaming output is cut off ({{formattedQuota}})',
                {
                  formattedQuota: formatQuotaPreview(field.value),
                }
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={props.form.control}
        name='quota_setting.low_quota_concurrency_threshold'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Low-Balance Concurrency Threshold')}</FormLabel>
            <FormControl>
              <Input
                type='number'
                min={0}
                value={field.value ?? ''}
                onChange={props.onNumberChange(field.onChange)}
                name={field.name}
                onBlur={field.onBlur}
                ref={field.ref}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Restrict in-flight concurrent requests when wallet or token balance drops below this level ({{formattedQuota}})',
                {
                  formattedQuota: formatQuotaPreview(field.value),
                }
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={props.form.control}
        name='quota_setting.low_quota_max_concurrency'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Low-Balance Max Concurrent Requests')}</FormLabel>
            <FormControl>
              <Input
                type='number'
                min={0}
                value={field.value ?? ''}
                onChange={props.onNumberChange(field.onChange)}
                name={field.name}
                onBlur={field.onBlur}
                ref={field.ref}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Maximum simultaneous in-flight requests allowed while under the low-balance threshold'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <SettingsFormGridItem span='full'>
        <FormField
          control={props.form.control}
          name='quota_setting.enable_stream_quota_cutoff'
          render={({ field }) => (
            <SettingsSwitchItem>
              <SettingsSwitchContent>
                <FormLabel>{t('Real-Time Stream Quota Cutoff')}</FormLabel>
                <FormDescription>
                  {t(
                    'Automatically terminate streaming generation once estimated token cost exceeds remaining balance plus overdraft buffer.'
                  )}
                </FormDescription>
              </SettingsSwitchContent>
              <FormControl>
                <Switch
                  checked={field.value}
                  onCheckedChange={field.onChange}
                  disabled={props.isPending}
                />
              </FormControl>
            </SettingsSwitchItem>
          )}
        />
      </SettingsFormGridItem>

      <SettingsFormGridItem span='full'>
        <FormField
          control={props.form.control}
          name='quota_setting.enable_upstream_error_rewrite'
          render={({ field }) => (
            <SettingsSwitchItem>
              <SettingsSwitchContent>
                <FormLabel>
                  {t('Rewrite Upstream Quota & Auth Errors')}
                </FormLabel>
                <FormDescription>
                  {t(
                    'Mask upstream channel balance exhaustion, invalid keys, and nested relay fingerprints as generic upstream busy errors.'
                  )}
                </FormDescription>
              </SettingsSwitchContent>
              <FormControl>
                <Switch
                  checked={field.value}
                  onCheckedChange={field.onChange}
                  disabled={props.isPending}
                />
              </FormControl>
            </SettingsSwitchItem>
          )}
        />
      </SettingsFormGridItem>
    </>
  )
}
