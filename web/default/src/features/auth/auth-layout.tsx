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
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { LanguageSwitcher } from '@/components/language-switcher'
import { StarryBackground } from '@/components/layout/components/starry-background'
import { ThemeSwitch } from '@/components/theme-switch'
import { Skeleton } from '@/components/ui/skeleton'
import { useSystemConfig } from '@/hooks/use-system-config'

type AuthLayoutProps = {
  children: React.ReactNode
}

export function AuthLayout({ children }: AuthLayoutProps) {
  const { t } = useTranslation()
  const { systemName, logo, loading } = useSystemConfig()

  return (
    <div className='prophet-sky-canvas relative isolate grid min-h-svh max-w-none overflow-x-clip'>
      <StarryBackground variant='hero' />

      <Link
        to='/'
        className='group absolute top-4 left-4 z-10 flex items-center gap-2.5 transition-opacity hover:opacity-85 sm:top-8 sm:left-8'
      >
        <div className='relative h-8 w-8 transition-transform duration-300 group-hover:scale-105'>
          {loading ? (
            <Skeleton className='absolute inset-0 rounded-lg' />
          ) : (
            <img
              src={logo}
              alt={t('Logo')}
              className='h-8 w-8 rounded-lg object-contain'
            />
          )}
        </div>
        {loading ? (
          <Skeleton className='h-6 w-24' />
        ) : (
          <h1 className='text-lg font-semibold tracking-tight'>{systemName}</h1>
        )}
      </Link>

      <div className='absolute top-4 right-4 z-10 flex items-center gap-1.5 sm:top-8 sm:right-8'>
        <LanguageSwitcher />
        <ThemeSwitch />
      </div>

      <div className='relative z-10 container flex items-center py-20 sm:py-12'>
        <div className='prophet-glass-panel relative mx-auto flex w-full flex-col justify-center overflow-hidden rounded-2xl px-5 py-7 sm:w-[468px] sm:rounded-3xl sm:p-9'>
          <div
            aria-hidden='true'
            className='pointer-events-none absolute inset-x-10 top-0 h-px bg-gradient-to-r from-transparent via-violet-400/75 to-transparent'
          />
          {children}
        </div>
      </div>
    </div>
  )
}
