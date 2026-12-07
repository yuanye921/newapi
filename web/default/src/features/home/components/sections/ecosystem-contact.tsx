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
import { Check, ScrollText } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { AnimateInView } from '@/components/animate-in-view'
import { cn } from '@/lib/utils'

import { PROPHET_EXTERNAL_LINKS, PROPHET_QQ_GROUPS } from '../../constants'
import { useCopyFeedback } from '../../hooks'

export function EcosystemContact() {
  const { t } = useTranslation()
  const { copiedId, copyText } = useCopyFeedback()

  return (
    <section
      id='section-ecosystem'
      className='relative z-10 px-5 pt-6 pb-20 sm:px-6 md:pb-24'
    >
      <div className='mx-auto max-w-6xl'>
        <AnimateInView
          animation='scale-in'
          className='prophet-bento-card relative overflow-hidden rounded-3xl p-6 sm:p-10'
        >
          <div
            aria-hidden='true'
            className='absolute inset-x-0 top-0 h-px bg-gradient-to-r from-blue-500/0 via-amber-400/70 to-violet-500/0'
          />
          <div
            aria-hidden='true'
            className='pointer-events-none absolute -bottom-20 -left-20 size-72 rounded-full opacity-15 blur-[95px] dark:opacity-20'
            style={{
              background:
                'radial-gradient(circle, #f59e0b 0%, transparent 70%)',
            }}
          />

          <div className='grid grid-cols-1 items-stretch gap-8 lg:grid-cols-12 lg:gap-10'>
            {/* Left Column: Prophet TV Interactive Fiction Collection */}
            <div className='flex flex-col justify-between lg:col-span-6'>
              <div>
                <div
                  aria-hidden='true'
                  className='mb-6 flex size-12 items-center justify-center rounded-2xl border border-amber-500/30 bg-gradient-to-br from-amber-500/20 to-violet-500/15 text-amber-600 dark:text-amber-300'
                >
                  <ScrollText className='size-6' strokeWidth={1.8} />
                </div>

                <h2 className='mb-4 text-2xl font-extrabold tracking-tight text-slate-900 sm:text-3xl dark:text-slate-50'>
                  {t('Prophet TV Interactive Fiction Collection')}
                </h2>
                <p className='max-w-lg text-sm leading-relaxed text-slate-600 sm:text-base dark:text-slate-300'>
                  {t(
                    'Fate has written the opening; the rest is yours to pen. A magical world project collection handcrafted solo by Benjielv.'
                  )}
                </p>
              </div>

              <div className='mt-8'>
                <a
                  href={PROPHET_EXTERNAL_LINKS.TV_HUB}
                  target='_blank'
                  rel='noopener noreferrer'
                  className='group inline-flex items-center justify-center gap-2.5 rounded-xl bg-gradient-to-r from-amber-300 via-amber-400 to-yellow-500 px-7 py-3.5 text-sm font-extrabold text-slate-950 shadow-[0_10px_28px_-6px_rgba(245,158,11,0.5)] transition-all hover:scale-[1.02] sm:text-base'
                >
                  <span>{t('Board the Express Train')}</span>
                  <span
                    aria-hidden='true'
                    className='transition-transform group-hover:translate-x-1'
                  >
                    ➔
                  </span>
                </a>
              </div>
            </div>

            {/* Right Column: Owl Post Contact Office */}
            <div className='prophet-inner-panel flex flex-col rounded-2xl p-5 sm:p-6 lg:col-span-6'>
              <div className='mb-4 flex items-center gap-3'>
                <div
                  aria-hidden='true'
                  className='flex size-10 items-center justify-center rounded-xl border border-violet-500/25 bg-violet-500/10 text-violet-600 dark:text-violet-300'
                >
                  <svg
                    className='size-5'
                    viewBox='0 0 24 24'
                    fill='none'
                    stroke='currentColor'
                    strokeWidth='1.8'
                  >
                    <path
                      strokeLinecap='round'
                      strokeLinejoin='round'
                      d='M5 5.5C6.5 4 8.5 4 12 4s5.5 0 7 1.5c1 2 1 5.5 0 9-1.3 4.2-4 6-7 6s-5.7-1.8-7-6c-1-3.5-1-7 0-9Z'
                    />
                    <circle cx='9.2' cy='10' r='1.8' />
                    <circle cx='14.8' cy='10' r='1.8' />
                    <path
                      strokeLinecap='round'
                      strokeLinejoin='round'
                      d='m12 12.2-1 1.6h2l-1-1.6Z'
                    />
                  </svg>
                </div>
                <div>
                  <h3 className='text-base font-bold text-slate-900 sm:text-lg dark:text-slate-50'>
                    {t('Owl Post Contact Office')}
                  </h3>
                  <p className='text-xs text-slate-500 dark:text-slate-400'>
                    {t('Click any group number or answer to copy quickly')}
                  </p>
                </div>
              </div>

              <div className='space-y-3'>
                {PROPHET_QQ_GROUPS.map((group) => {
                  const isNumCopied = copiedId === group.id
                  const answerCopyId = `${group.id}-answer`
                  const isAnswerCopied = copiedId === answerCopyId
                  const answerValue = group.answerValue

                  return (
                    <div
                      key={group.id}
                      className={cn(
                        'rounded-xl border border-indigo-500/12 bg-white/80 p-3.5 transition-colors dark:border-violet-300/12 dark:bg-slate-900/45',
                        group.hoverBorderClass
                      )}
                    >
                      <div className='flex flex-wrap items-center justify-between gap-2'>
                        <span className='text-sm font-bold text-slate-900 dark:text-slate-100'>
                          {t(group.nameKey)}
                        </span>
                        <button
                          type='button'
                          onClick={() => copyText(group.number, group.id)}
                          className='inline-flex items-center gap-1.5 font-mono text-sm font-bold text-amber-600 transition-colors hover:text-amber-500 dark:text-amber-400 dark:hover:text-amber-300'
                        >
                          <span>{group.number}</span>
                          <span className='inline-flex items-center gap-1 rounded border border-indigo-500/15 px-2 py-0.5 font-sans text-xs font-medium text-slate-600 dark:border-violet-300/15 dark:text-slate-300'>
                            {isNumCopied ? (
                              <>
                                <Check
                                  aria-hidden='true'
                                  className='size-3 text-emerald-500'
                                />
                                <span className='text-emerald-600 dark:text-emerald-400'>
                                  {t('Copied')}
                                </span>
                              </>
                            ) : (
                              t('Copy')
                            )}
                          </span>
                        </button>
                      </div>

                      {group.answerLabelKey && answerValue ? (
                        <div className='mt-1.5 flex flex-wrap items-center justify-between gap-2 text-xs text-slate-600 dark:text-slate-400'>
                          <span>
                            {t(group.descKey)} · {t(group.answerLabelKey)}{' '}
                            <b className='font-semibold text-slate-900 dark:text-slate-100'>
                              {answerValue}
                            </b>
                          </span>
                          <button
                            type='button'
                            onClick={() =>
                              copyText(answerValue, answerCopyId)
                            }
                            className='text-xs underline decoration-dotted underline-offset-4 transition-colors hover:text-violet-600 dark:hover:text-violet-300'
                          >
                            {isAnswerCopied ? t('Copied') : t('Copy Answer')}
                          </button>
                        </div>
                      ) : (
                        <p className='mt-1 text-xs text-slate-600 dark:text-slate-400'>
                          {t(group.descKey)}
                        </p>
                      )}
                    </div>
                  )
                })}
              </div>
            </div>
          </div>
        </AnimateInView>
      </div>
    </section>
  )
}
