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
import { useId, type SVGProps } from 'react'

import { cn } from '@/lib/utils'

export function ProphetLogo(props: SVGProps<SVGSVGElement>) {
  const uid = useId().replaceAll(':', '')
  const orbId = `prophet-orb-${uid}`
  const rimId = `prophet-rim-${uid}`
  const glowId = `prophet-glow-${uid}`
  const starId = `prophet-star-${uid}`
  const baseId = `prophet-base-${uid}`

  return (
    <svg
      viewBox='0 0 64 64'
      fill='none'
      xmlns='http://www.w3.org/2000/svg'
      aria-hidden='true'
      {...props}
      className={cn('size-7 shrink-0', props.className)}
    >
      <defs>
        <radialGradient
          id={orbId}
          cx='24'
          cy='16'
          r='33'
          gradientUnits='userSpaceOnUse'
        >
          <stop offset='0%' stopColor='#38bdf8' />
          <stop offset='36%' stopColor='#6366f1' />
          <stop offset='72%' stopColor='#6d28d9' />
          <stop offset='100%' stopColor='#2e1065' />
        </radialGradient>
        <linearGradient
          id={rimId}
          x1='12'
          y1='6'
          x2='52'
          y2='46'
          gradientUnits='userSpaceOnUse'
        >
          <stop offset='0%' stopColor='#e0f2fe' />
          <stop offset='50%' stopColor='#c4b5fd' />
          <stop offset='100%' stopColor='#fcd34d' />
        </linearGradient>
        <radialGradient
          id={glowId}
          cx='32'
          cy='25.5'
          r='13'
          gradientUnits='userSpaceOnUse'
        >
          <stop offset='0%' stopColor='#fef08a' stopOpacity='0.68' />
          <stop offset='55%' stopColor='#c084fc' stopOpacity='0.26' />
          <stop offset='100%' stopColor='#4f46e5' stopOpacity='0' />
        </radialGradient>
        <linearGradient
          id={starId}
          x1='25'
          y1='17'
          x2='39'
          y2='35'
          gradientUnits='userSpaceOnUse'
        >
          <stop offset='0%' stopColor='#ffffff' />
          <stop offset='40%' stopColor='#fef08a' />
          <stop offset='100%' stopColor='#fbbf24' />
        </linearGradient>
        <linearGradient
          id={baseId}
          x1='17'
          y1='43'
          x2='47'
          y2='56'
          gradientUnits='userSpaceOnUse'
        >
          <stop offset='0%' stopColor='#fef08a' />
          <stop offset='45%' stopColor='#f59e0b' />
          <stop offset='100%' stopColor='#d97706' />
        </linearGradient>
      </defs>
      <circle
        cx='32'
        cy='25.5'
        r='20.5'
        fill={`url(#${orbId})`}
        stroke={`url(#${rimId})`}
        strokeWidth='2.4'
      />
      <path
        d='M15.5 29.2C20.6 34.4 27.2 32.6 32 25.5C36.8 18.4 43.4 17 48.5 21.8'
        stroke='#bae6fd'
        strokeWidth='2.1'
        strokeLinecap='round'
        opacity='0.42'
      />
      <circle cx='32' cy='25.5' r='12.5' fill={`url(#${glowId})`} />
      <path
        d='M32 14.2L34.9 22.6L43.3 25.5L34.9 28.4L32 36.8L29.1 28.4L20.7 25.5L29.1 22.6L32 14.2Z'
        fill={`url(#${starId})`}
      />
      <path
        d='M17.8 18.8C20.1 13.2 25.4 9.5 31.5 9.1'
        stroke='#ffffff'
        strokeWidth='2.9'
        strokeLinecap='round'
        opacity='0.92'
      />
      <circle cx='16.5' cy='22.9' r='1.35' fill='#ffffff' opacity='0.86' />
      <path
        d='M19.5 42.8C24.2 46.7 39.8 46.7 44.5 42.8L42.2 49.5H21.8L19.5 42.8Z'
        fill={`url(#${baseId})`}
        stroke='#92400e'
        strokeWidth='1'
        strokeLinejoin='round'
      />
      <rect
        x='17'
        y='49.2'
        width='30'
        height='6.4'
        rx='3.2'
        fill={`url(#${baseId})`}
        stroke='#92400e'
        strokeWidth='1'
      />
      <path
        d='M19 42.5C24.2 46.5 39.8 46.5 45 42.5'
        stroke='#fef9c3'
        strokeWidth='2'
        strokeLinecap='round'
      />
    </svg>
  )
}
