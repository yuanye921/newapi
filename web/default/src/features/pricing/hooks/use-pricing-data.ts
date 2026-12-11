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
import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'

import { useStatus } from '@/hooks/use-status'
import { resolveModelProvider } from '@/lib/lobe-icon'

import { getPricing } from '../api'
import type { PricingVendor } from '../types'

export function usePricingData() {
  const { status } = useStatus()

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['pricing'],
    queryFn: getPricing,
    staleTime: 30 * 1000,
    refetchInterval: 30 * 1000,
  })

  // Ensure rates never reach zero to prevent division errors
  const priceRate = useMemo(
    () => Math.max((status?.price as number) ?? 1, 0.001),
    [status?.price]
  )
  const usdExchangeRate = useMemo(
    () => Math.max((status?.usd_exchange_rate as number) ?? priceRate, 0.001),
    [status?.usd_exchange_rate, priceRate]
  )

  const { models, vendors } = useMemo(() => {
    if (!data?.data || !data?.vendors) {
      return { models: [], vendors: data?.vendors ?? [] }
    }

    const vendorMap = new Map(data.vendors.map((v) => [v.id, v]))
    const vendorByName = new Map(data.vendors.map((v) => [v.name, v]))
    const extraVendors = new Map<string, PricingVendor>()
    let syntheticVendorId = -1

    const enrichedModels = data.data.map((model) => {
      const dbVendor = model.vendor_id
        ? vendorMap.get(model.vendor_id)
        : undefined
      const inferred = resolveModelProvider(model.model_name)
      const matchedVendor =
        dbVendor ||
        (inferred ? vendorByName.get(inferred.vendorName) : undefined)

      if (!matchedVendor && inferred && !extraVendors.has(inferred.vendorName)) {
        extraVendors.set(inferred.vendorName, {
          id: syntheticVendorId--,
          name: inferred.vendorName,
          icon: inferred.vendorIcon,
        })
      }

      const vendorName = matchedVendor?.name || inferred?.vendorName
      const vendorIcon = matchedVendor?.icon || inferred?.vendorIcon
      let resolvedModelIcon = model.icon
      if (!resolvedModelIcon && inferred) {
        if (inferred.icon !== inferred.vendorIcon || !vendorIcon) {
          resolvedModelIcon = inferred.icon
        }
      }

      return {
        ...model,
        key: model.model_name,
        icon: resolvedModelIcon,
        vendor_name: vendorName,
        vendor_icon: vendorIcon,
        vendor_description: matchedVendor?.description,
        group_ratio: data.group_ratio,
      }
    })

    return {
      models: enrichedModels,
      vendors:
        extraVendors.size > 0
          ? [...data.vendors, ...extraVendors.values()]
          : data.vendors,
    }
  }, [data])

  return {
    models,
    vendors,
    groupRatio: data?.group_ratio ?? {},
    usableGroup: data?.usable_group ?? {},
    endpointMap: data?.supported_endpoint ?? {},
    autoGroups: data?.auto_groups ?? [],
    modelOrder: data?.model_order,
    isLoading,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  }
}
