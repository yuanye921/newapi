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
import { cn } from '@/lib/utils'

export type StarryBackgroundVariant = 'hero' | 'subtle' | 'console'

interface StarryBackgroundProps {
  variant?: StarryBackgroundVariant
  className?: string
}

const DISTANT_STARS: readonly [number, number, number][] = [
  [68, 74, 0.85],
  [192, 48, 0.75],
  [364, 142, 0.85],
  [485, 66, 0.75],
  [612, 118, 0.9],
  [744, 52, 0.8],
  [892, 88, 0.85],
  [1024, 62, 0.75],
  [1362, 94, 0.9],
  [96, 268, 0.8],
  [278, 312, 0.85],
  [528, 245, 0.75],
  [695, 285, 0.85],
  [945, 238, 0.8],
  [1195, 296, 0.9],
  [1385, 254, 0.75],
  [132, 465, 0.85],
  [418, 492, 0.8],
  [785, 446, 0.85],
  [1065, 478, 0.75],
  [1295, 432, 0.85],
  [74, 712, 0.85],
  [385, 748, 0.75],
  [642, 695, 0.9],
  [912, 735, 0.8],
  [1148, 688, 0.85],
  [1354, 742, 0.75],
  [224, 895, 0.85],
  [568, 918, 0.8],
  [848, 882, 0.85],
  [1235, 912, 0.9],
]

export function StarryBackground(props: StarryBackgroundProps) {
  const variant = props.variant ?? 'hero'
  const isConsole = variant === 'console'
  const isHero = variant === 'hero'

  let svgOpacityClass = 'opacity-25 dark:opacity-70'
  if (isHero) {
    svgOpacityClass = 'opacity-35 dark:opacity-95'
  } else if (isConsole) {
    svgOpacityClass = 'opacity-15 dark:opacity-45'
  }

  return (
    <div
      aria-hidden='true'
      className={cn(
        'pointer-events-none fixed inset-0 z-0 overflow-hidden',
        isConsole && 'hidden [[data-theme-preset]_&]:!hidden sm:block',
        props.className
      )}
    >
      {/* Swirling Cosmic Nebula Clouds */}
      {!isConsole && (
        <>
          <div
            className={cn(
              'absolute -top-32 left-[5%] h-[28rem] w-[42rem] -rotate-12 rounded-full blur-[135px]',
              isHero
                ? 'opacity-20 dark:opacity-25'
                : 'opacity-14 dark:opacity-18'
            )}
            style={{
              background:
                'radial-gradient(circle, #4f46e5 0%, transparent 72%)',
            }}
          />
          <div
            className={cn(
              'absolute top-16 right-[4%] h-[32rem] w-[36rem] rounded-full blur-[140px]',
              isHero
                ? 'opacity-15 dark:opacity-22'
                : 'opacity-10 dark:opacity-16'
            )}
            style={{
              background:
                'radial-gradient(circle, #9333ea 0%, transparent 70%)',
            }}
          />
          <div
            className={cn(
              'absolute top-[30%] left-[42%] h-[18rem] w-[24rem] rounded-full blur-[120px]',
              isHero
                ? 'opacity-10 dark:opacity-15'
                : 'opacity-6 dark:opacity-10'
            )}
            style={{
              background:
                'radial-gradient(circle, #f59e0b 0%, transparent 72%)',
            }}
          />
          <div
            className={cn(
              'absolute bottom-8 left-[15%] h-[26rem] w-[40rem] rounded-full blur-[150px]',
              isHero
                ? 'opacity-12 dark:opacity-18'
                : 'opacity-8 dark:opacity-13'
            )}
            style={{
              background:
                'radial-gradient(circle, #2563eb 0%, transparent 72%)',
            }}
          />
        </>
      )}

      {/* Multi-Depth Vector Starfield & Subtle Astrological Constellations */}
      <svg
        className={cn(
          'absolute inset-0 h-full w-full transition-opacity duration-500',
          svgOpacityClass
        )}
        viewBox='0 0 1440 1000'
        preserveAspectRatio='xMidYMid slice'
      >
        {!isConsole && (
          <g
            className={
              isHero
                ? 'opacity-40 dark:opacity-25'
                : 'opacity-25 dark:opacity-16'
            }
            stroke='#a78bfa'
            strokeWidth='0.75'
            strokeDasharray='2 3'
          >
            <polyline fill='none' points='145,130 210,98 282,126 335,84' />
            <polyline fill='none' points='1095,112 1168,148 1245,118 1310,162' />
            <polyline fill='none' points='180,620 248,665 312,642' />
          </g>
        )}

        <g className='fill-indigo-400/50 dark:fill-slate-200/45'>
          {DISTANT_STARS.map(([cx, cy, r]) => (
            <circle key={`${cx}-${cy}`} cx={cx} cy={cy} r={r} />
          ))}
        </g>

        <g className='prophet-twinkle-a'>
          <circle cx='145' cy='130' r='1.45' fill='#38bdf8' />
          <circle cx='282' cy='126' r='1.35' fill='#c084fc' />
          <circle cx='540' cy='156' r='1.35' fill='#38bdf8' />
          <circle cx='825' cy='134' r='1.55' fill='#fbbf24' />
          <circle cx='1095' cy='112' r='1.45' fill='#38bdf8' />
          <circle cx='1245' cy='118' r='1.55' fill='#fbbf24' />
          <circle cx='180' cy='620' r='1.45' fill='#a78bfa' />
          <circle cx='1012' cy='596' r='1.35' fill='#38bdf8' />
          <circle cx='1320' cy='585' r='1.45' fill='#f59e0b' />
        </g>

        <g className='prophet-twinkle-b'>
          <circle cx='210' cy='98' r='1.55' fill='#fbbf24' />
          <circle cx='335' cy='84' r='1.35' fill='#38bdf8' />
          <circle cx='668' cy='182' r='1.35' fill='#a78bfa' />
          <circle cx='1168' cy='148' r='1.35' fill='#c084fc' />
          <circle cx='1310' cy='162' r='1.45' fill='#38bdf8' />
          <circle cx='88' cy='382' r='1.45' fill='#fbbf24' />
          <circle cx='615' cy='395' r='1.25' fill='#38bdf8' />
          <circle cx='1248' cy='368' r='1.45' fill='#a78bfa' />
          <circle cx='248' cy='665' r='1.35' fill='#fbbf24' />
          <circle cx='492' cy='836' r='1.45' fill='#38bdf8' />
          <circle cx='1086' cy='828' r='1.45' fill='#fbbf24' />
        </g>

        {!isConsole && (
          <g className='prophet-twinkle-c'>
            <path
              d='M118 192l1.3 3.7 3.7 1.3-3.7 1.3-1.3 3.7-1.3-3.7-3.7-1.3 3.7-1.3z'
              fill='#fbbf24'
              opacity='0.85'
            />
            <path
              d='M976 164l1.5 4.2 4.2 1.5-4.2 1.5-1.5 4.2-1.5-4.2-4.2-1.5 4.2-1.5z'
              fill='#38bdf8'
              opacity='0.8'
            />
            <path
              d='M1348 205l1.2 3.3 3.3 1.2-3.3 1.2-1.2 3.3-1.2-3.3-3.3-1.2 3.3-1.2z'
              fill='#c084fc'
              opacity='0.75'
            />
            <path
              d='M312 642l1.3 3.5 3.5 1.3-3.5 1.3-1.3 3.5-1.3-3.5-3.5-1.3 3.5-1.3z'
              fill='#38bdf8'
              opacity='0.75'
            />
            <path
              d='M1188 760l1.4 3.8 3.8 1.4-3.8 1.4-1.4 3.8-1.4-3.8-3.8-1.4 3.8-1.4z'
              fill='#fbbf24'
              opacity='0.8'
            />
          </g>
        )}
      </svg>
    </div>
  )
}
