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
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  getSuccessRateDotClass,
  getSuccessRateTextClass,
} from '@/features/performance-metrics/lib/format'
import { cn } from '@/lib/utils'

export type ModelPerfBadgeData = {
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
  recent_success_rates?: number[]
}

export interface ModelPerfBadgeProps extends React.HTMLAttributes<HTMLDivElement> {
  perf: ModelPerfBadgeData | undefined
}

const TIMELINE_SLOTS = [
  0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17,
] as const

function formatCardUptime(pct: number): string {
  if (!Number.isFinite(pct)) return '—'
  if (pct >= 100) return '100%'
  return `${pct.toFixed(2)}%`
}

function formatCardLatency(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '—'
  if (ms >= 1_000) return `${(ms / 1_000).toFixed(2)}s`
  return `${Math.round(ms)}ms`
}

function formatCardThroughput(tps: number): string {
  if (!Number.isFinite(tps) || tps <= 0) return '—'
  if (tps >= 1_000) return `${(tps / 1_000).toFixed(1)}Kt/s`
  return `${tps.toFixed(1)}t/s`
}

export const ModelPerfBadge = memo(function ModelPerfBadge(
  props: ModelPerfBadgeProps
) {
  const { t } = useTranslation()
  const perf = props.perf
  const hasPerf = Boolean(perf)

  const recentRates =
    perf?.recent_success_rates?.filter((rate) => Number.isFinite(rate)) ?? []
  let activeRates: number[] = []
  if (recentRates.length > 0) {
    activeRates = recentRates.slice(-TIMELINE_SLOTS.length)
  } else if (perf && Number.isFinite(perf.success_rate)) {
    activeRates = [perf.success_rate]
  }
  const emptyLeadingCount = Math.max(
    0,
    TIMELINE_SLOTS.length - activeRates.length
  )

  const uptimeTooltip =
    perf && Number.isFinite(perf.success_rate)
      ? `${t('Success rate')}: ${perf.success_rate.toFixed(2)}%`
      : t('Performance data is not yet available for this model.')

  return (
    <div
      className={cn(
        'flex min-w-0 flex-wrap items-end gap-x-3.5 gap-y-1.5 tabular-nums sm:gap-x-4',
        props.className
      )}
    >
      <div title={uptimeTooltip} className='shrink-0'>
        <div className='flex items-baseline justify-between gap-2 text-[11px] leading-4'>
          <span className='text-muted-foreground/75'>{t('Status short')}</span>
          <span
            className={cn(
              'font-mono text-[11px] font-medium',
              perf && Number.isFinite(perf.success_rate)
                ? getSuccessRateTextClass(perf.success_rate)
                : 'text-muted-foreground/50'
            )}
          >
            {perf ? formatCardUptime(perf.success_rate) : '—'}
          </span>
        </div>
        <div
          role='img'
          aria-label={uptimeTooltip}
          className='mt-1 flex h-3.5 items-center gap-[2px]'
        >
          {TIMELINE_SLOTS.map((slot) => {
            const rateIndex = slot - emptyLeadingCount
            const rate = rateIndex >= 0 ? activeRates[rateIndex] : undefined
            const barClass =
              rate === undefined
                ? 'bg-slate-400/20 dark:bg-white/[0.1]'
                : getSuccessRateDotClass(rate)

            return (
              <span
                key={slot}
                aria-hidden='true'
                className={cn('h-3.5 w-[3px] rounded-[1.5px]', barClass)}
              />
            )
          })}
        </div>
      </div>

      <div title={t('Average latency')} className='min-w-0'>
        <div className='text-muted-foreground/75 text-[11px] leading-4'>
          {t('Latency short')}
        </div>
        <div
          className={cn(
            'mt-1 font-mono text-xs leading-3.5 font-semibold whitespace-nowrap',
            hasPerf ? 'text-foreground' : 'text-muted-foreground/50'
          )}
        >
          {perf ? formatCardLatency(perf.avg_latency_ms) : '—'}
        </div>
      </div>

      <div title={t('Throughput')} className='min-w-0'>
        <div className='text-muted-foreground/75 text-[11px] leading-4'>
          {t('Throughput short')}
        </div>
        <div
          className={cn(
            'mt-1 font-mono text-xs leading-3.5 font-semibold whitespace-nowrap',
            hasPerf ? 'text-foreground' : 'text-muted-foreground/50'
          )}
        >
          {perf ? formatCardThroughput(perf.avg_tps) : '—'}
        </div>
      </div>
    </div>
  )
})
