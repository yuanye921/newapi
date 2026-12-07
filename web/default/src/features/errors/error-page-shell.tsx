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
import { StarryBackground } from '@/components/layout/components/starry-background'
import { cn } from '@/lib/utils'

export interface ErrorPageShellProps {
  code: number | string
  title: React.ReactNode
  description: React.ReactNode
  hint?: React.ReactNode
  actions?: React.ReactNode
  className?: string
}

export function ErrorPageShell({
  code,
  title,
  description,
  hint,
  actions,
  className,
}: ErrorPageShellProps) {
  return (
    <div
      className={cn(
        'prophet-sky-canvas relative isolate flex min-h-svh w-full items-center justify-center overflow-hidden px-4 py-12',
        className
      )}
    >
      <StarryBackground variant='hero' />
      <div className='prophet-glass-panel relative z-10 mx-auto flex w-full max-w-lg flex-col items-center overflow-hidden rounded-3xl px-6 py-10 text-center sm:px-10 sm:py-12'>
        <div
          aria-hidden='true'
          className='pointer-events-none absolute inset-x-10 top-0 h-px bg-gradient-to-r from-transparent via-violet-400/75 to-transparent'
        />
        <h1 className='bg-gradient-to-r from-indigo-600 via-violet-600 to-amber-500 bg-clip-text text-[5.5rem] leading-none font-extrabold tracking-tight text-transparent sm:text-[6.5rem] dark:from-indigo-300 dark:via-violet-300 dark:to-amber-300'>
          {code}
        </h1>
        <span className='mt-3 text-lg font-semibold tracking-tight'>
          {title}
        </span>
        <p className='text-muted-foreground mt-2 text-center text-sm leading-relaxed sm:text-base'>
          {description}
        </p>
        {hint && (
          <p className='text-muted-foreground/80 mt-2 text-center text-xs sm:text-sm'>
            {hint}
          </p>
        )}
        {actions && (
          <div className='mt-7 flex flex-wrap items-center justify-center gap-3'>
            {actions}
          </div>
        )}
      </div>
    </div>
  )
}
