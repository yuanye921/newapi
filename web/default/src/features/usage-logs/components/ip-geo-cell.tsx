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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import { useCallback, useSyncExternalStore } from 'react'
import { useTranslation } from 'react-i18next'

import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { cn } from '@/lib/utils'

import { getIpGeo } from '../api'

const requestedIps = new Set<string>()
const listeners = new Set<() => void>()

function subscribeRequestedIps(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

function markIpRequested(ip: string) {
  if (requestedIps.has(ip)) return
  requestedIps.add(ip)
  for (const listener of listeners) {
    listener()
  }
}

function useIsIpRequested(ip: string): boolean {
  return useSyncExternalStore(
    subscribeRequestedIps,
    () => requestedIps.has(ip),
    () => false
  )
}

interface IpGeoCellProps {
  ip?: string
  sensitiveVisible?: boolean
  inline?: boolean
  className?: string
}

export function IpGeoCell({
  ip,
  sensitiveVisible = true,
  inline = false,
  className,
}: IpGeoCellProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { copyToClipboard } = useCopyToClipboard()

  const normalizedIp = (ip ?? '').trim()
  const requested = useIsIpRequested(normalizedIp)
  const cachedRegion = normalizedIp
    ? queryClient.getQueryData<string>(['ip-geo', normalizedIp])
    : undefined

  const {
    data: region,
    isFetching,
    isError,
    refetch,
  } = useQuery({
    queryKey: ['ip-geo', normalizedIp],
    queryFn: async () => {
      const res = await getIpGeo(normalizedIp)
      if (!res.success || !res.data?.region) {
        throw new Error(res.message || t('Region unavailable'))
      }
      return res.data.region
    },
    enabled: Boolean(normalizedIp) && (requested || Boolean(cachedRegion)),
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: 1000 * 60 * 60,
    retry: false,
  })

  const handleLookup = useCallback(
    (e: React.MouseEvent) => {
      e.stopPropagation()
      if (!normalizedIp) return
      if (requested) {
        void refetch()
        return
      }
      markIpRequested(normalizedIp)
    },
    [normalizedIp, refetch, requested]
  )

  const handleCopyIp = useCallback(
    (e: React.MouseEvent) => {
      e.stopPropagation()
      if (!normalizedIp || !sensitiveVisible) return
      void copyToClipboard(normalizedIp)
    },
    [copyToClipboard, normalizedIp, sensitiveVisible]
  )

  if (!normalizedIp) {
    return <span className='text-muted-foreground/50 text-xs'>-</span>
  }

  if (!sensitiveVisible) {
    return (
      <span className='text-muted-foreground font-mono text-xs select-none'>
        ••••
      </span>
    )
  }

  const resolvedRegion = region ?? cachedRegion

  let regionControl: React.ReactNode
  if (resolvedRegion) {
    regionControl = (
      <span
        className='text-muted-foreground max-w-[180px] truncate text-[11px] leading-snug'
        title={resolvedRegion}
      >
        {resolvedRegion}
      </span>
    )
  } else if (isFetching) {
    regionControl = (
      <span className='text-muted-foreground inline-flex items-center gap-1 text-[11px] leading-snug'>
        <Loader2 className='size-2.5 animate-spin' aria-hidden='true' />
        <span>{t('Fetching region...')}</span>
      </span>
    )
  } else {
    regionControl = (
      <button
        type='button'
        onClick={handleLookup}
        className={cn(
          'w-fit text-left text-[11px] leading-snug underline underline-offset-2 transition-colors focus-visible:outline-none',
          isError
            ? 'text-amber-600 hover:text-amber-500 dark:text-amber-400 dark:hover:text-amber-300'
            : 'text-emerald-600 hover:text-emerald-500 dark:text-emerald-400 dark:hover:text-emerald-300'
        )}
      >
        {isError ? t('Retry Region') : t('Get Region')}
      </button>
    )
  }

  return (
    <div
      className={cn(
        inline
          ? 'inline-flex flex-wrap items-center gap-2'
          : 'flex min-w-0 flex-col gap-0.5',
        className
      )}
    >
      <button
        type='button'
        onClick={handleCopyIp}
        title={normalizedIp}
        className='text-foreground/90 hover:text-foreground w-fit max-w-[155px] truncate text-left font-mono text-xs tabular-nums hover:underline focus-visible:outline-none'
      >
        {normalizedIp}
      </button>
      {regionControl}
    </div>
  )
}
