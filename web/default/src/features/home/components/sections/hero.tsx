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
import { ArrowRight, Check, Copy } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { PROPHET_ENDPOINTS, PROPHET_EXTERNAL_LINKS } from '../../constants'
import { useCopyFeedback } from '../../hooks'

const HERO_HIGHLIGHTS = [
  'Pure & Unwatered',
  '1:1 Top-up',
  'Transparent Source',
] as const

export function Hero() {
  const { t } = useTranslation()
  const { copiedId, copyText } = useCopyFeedback()

  return (
    <section className='relative z-10 px-5 pt-28 pb-14 sm:px-6 md:pt-36 md:pb-20'>
      <div className='mx-auto grid max-w-6xl grid-cols-1 items-center gap-10 lg:grid-cols-12 lg:gap-8'>
        {/* Left Column: Title, tagline, quick actions, and highlights */}
        <div className='flex flex-col items-start text-left lg:col-span-6'>
          <div
            className='landing-animate-fade-up mb-6 inline-flex items-center gap-2 rounded-full border border-violet-500/25 bg-violet-500/10 px-3.5 py-1.5 text-xs font-medium text-violet-700 dark:border-violet-400/25 dark:text-violet-300'
            style={{ animationDelay: '0ms' }}
          >
            <span className='relative flex size-2'>
              <span className='absolute inline-flex h-full w-full animate-ping rounded-full bg-amber-400 opacity-75' />
              <span className='relative inline-flex size-2 rounded-full bg-amber-400' />
            </span>
            <span>{t('Astral Magic Hub · Dual-Line Direct Access')}</span>
          </div>

          <h1
            className='landing-animate-fade-up text-4xl leading-[1.15] font-extrabold tracking-tight text-slate-900 sm:text-5xl lg:text-[3.4rem] dark:text-slate-50'
            style={{ animationDelay: '60ms' }}
          >
            <span>{t('Prophet')} </span>
            <span className='bg-gradient-to-r from-blue-600 via-violet-600 to-amber-500 bg-clip-text text-transparent dark:from-blue-400 dark:via-violet-400 dark:to-amber-400'>
              API
            </span>
          </h1>

          <p
            className='landing-animate-fade-up mt-4 text-lg font-medium tracking-wide text-slate-600 italic sm:text-xl dark:text-slate-400'
            style={{ animationDelay: '120ms' }}
          >
            {t('“Peer through the mists of time, connect boundless magic”')}
          </p>

          <div
            className='landing-animate-fade-up mt-8 flex flex-wrap items-center gap-3'
            style={{ animationDelay: '180ms' }}
          >
            <Link
              to='/keys'
              className='group inline-flex h-11 items-center gap-2 rounded-xl bg-gradient-to-r from-indigo-600 via-violet-600 to-purple-600 px-5 text-sm font-semibold text-white shadow-[0_8px_26px_-6px_rgba(124,58,237,0.55)] transition-all hover:brightness-110'
            >
              <span>{t('Get API Key')}</span>
              <ArrowRight
                aria-hidden='true'
                className='size-4 transition-transform group-hover:translate-x-0.5'
              />
            </Link>

            <Link
              to='/wallet'
              className='prophet-bento-card inline-flex h-11 items-center gap-2 rounded-xl px-5 text-sm font-medium text-slate-900 dark:text-slate-100'
            >
              <span>{t('Prophet Crystal Top-up')}</span>
            </Link>

            <a
              href={PROPHET_EXTERNAL_LINKS.TV_HUB}
              target='_blank'
              rel='noopener noreferrer'
              className='inline-flex h-11 items-center gap-1.5 rounded-xl border border-amber-500/30 bg-amber-500/10 px-4 text-sm font-semibold text-amber-700 transition-colors hover:bg-amber-500/15 dark:text-amber-300'
            >
              <span>{t('Prophet TV Fiction')}</span>
              <span aria-hidden='true'>➔</span>
            </a>
          </div>

          <div
            className='landing-animate-fade-up mt-9 flex w-full flex-wrap items-center gap-x-6 gap-y-2 border-t border-indigo-500/15 pt-6 text-xs font-medium text-slate-600 dark:border-violet-300/12 dark:text-slate-400'
            style={{ animationDelay: '240ms' }}
          >
            {HERO_HIGHLIGHTS.map((itemKey) => (
              <span key={itemKey} className='inline-flex items-center gap-1.5'>
                <Check
                  aria-hidden='true'
                  className='size-4 text-emerald-600 dark:text-emerald-400'
                  strokeWidth={2.5}
                />
                <span>{t(itemKey)}</span>
              </span>
            ))}
          </div>
        </div>

        {/* Right Column: Floo Network Endpoints Card + Orbital Rings */}
        <div
          className='landing-animate-fade-up relative lg:col-span-6'
          style={{ animationDelay: '300ms' }}
        >
          <div
            aria-hidden='true'
            className='pointer-events-none absolute -inset-8 -z-10 flex items-center justify-center'
          >
            <div
              className='size-80 rounded-full border border-violet-500/15 sm:size-[23rem] dark:border-violet-400/15'
              style={{ transform: 'rotate(-18deg) scaleY(0.54)' }}
            />
            <div
              className='absolute size-72 rounded-full border border-amber-500/15 sm:size-[21rem] dark:border-amber-300/15'
              style={{ transform: 'rotate(36deg) scaleY(0.58)' }}
            />
          </div>

          <div className='prophet-bento-card relative overflow-hidden rounded-2xl p-6 sm:p-7'>
            <div
              aria-hidden='true'
              className=' absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-violet-500/75 to-transparent dark:via-violet-400/75'
            />

            <div className='mb-5 flex items-center justify-between gap-3'>
              <div className='flex items-center gap-3'>
                <div
                  aria-hidden='true'
                  className='flex size-10 shrink-0 items-center justify-center rounded-xl border border-violet-500/25 bg-gradient-to-br from-blue-500/15 to-violet-500/20 text-violet-600 dark:text-violet-300'
                >
                  <svg
                    className='size-5'
                    viewBox='0 0 24 24'
                    fill='none'
                    stroke='currentColor'
                    strokeWidth='1.8'
                  >
                    <circle cx='12' cy='12' r='9' opacity='0.4' />
                    <ellipse
                      cx='12'
                      cy='12'
                      rx='9'
                      ry='3.8'
                      transform='rotate(-24 12 12)'
                    />
                    <circle cx='12' cy='12' r='2.2' fill='currentColor' />
                  </svg>
                </div>
                <div>
                  <h2 className='text-base font-bold tracking-tight text-slate-900 sm:text-lg dark:text-slate-50'>
                    {t('Floo Network Endpoints')}
                  </h2>
                  <p className='text-xs text-slate-500 dark:text-slate-400'>
                    {t(
                      'Click to copy the full URL and paste into your client API Address / Base URL'
                    )}
                  </p>
                </div>
              </div>

              <div className='inline-flex shrink-0 items-center gap-1.5 rounded-full border border-emerald-500/25 bg-emerald-500/10 px-2.5 py-1 text-xs font-medium text-emerald-700 dark:text-emerald-400'>
                <span className='size-1.5 rounded-full bg-emerald-500' />
                <span>{t('Dual Lines Online')}</span>
              </div>
            </div>

            <div className='space-y-4'>
              {PROPHET_ENDPOINTS.map((endpoint) => {
                const isCopied = copiedId === endpoint.id
                return (
                  <div
                    key={endpoint.id}
                    className={cn(
                      'prophet-inner-panel rounded-xl p-4 transition-colors',
                      endpoint.hoverBorderClass
                    )}
                  >
                    <div className='mb-2 flex items-center justify-between gap-2'>
                      <span className='inline-flex items-center gap-2 text-xs font-semibold tracking-wide text-slate-600 dark:text-slate-300'>
                        <span
                          aria-hidden='true'
                          className={cn('size-2 rounded-full', endpoint.dotClass)}
                        />
                        {t(endpoint.labelKey)}
                      </span>
                      <button
                        type='button'
                        onClick={() => copyText(endpoint.url, endpoint.id)}
                        className={cn(
                          'inline-flex items-center gap-1 rounded-lg border border-indigo-500/15 px-3 py-1 text-xs font-medium text-slate-600 transition-all dark:border-violet-300/15 dark:text-slate-300',
                          endpoint.hoverBtnClass
                        )}
                      >
                        {isCopied ? (
                          <>
                            <Check
                              aria-hidden='true'
                              className='size-3.5 text-emerald-500'
                            />
                            <span className='text-emerald-600 dark:text-emerald-400'>
                              {t('Copied')}
                            </span>
                          </>
                        ) : (
                          <>
                            <Copy aria-hidden='true' className='size-3' />
                            <span>{t('Copy')}</span>
                          </>
                        )}
                      </button>
                    </div>
                    <code className='block font-mono text-xs font-medium break-all text-emerald-700 sm:text-sm dark:text-emerald-400'>
                      {endpoint.url}
                    </code>
                  </div>
                )
              })}
            </div>

            <p className='mt-4 text-xs leading-relaxed text-slate-500 dark:text-slate-400'>
              {t(
                'Tip: Clients such as SillyTavern and Cherry Studio can paste the full URL (including /v1) directly.'
              )}
            </p>
          </div>
        </div>
      </div>
    </section>
  )
}
