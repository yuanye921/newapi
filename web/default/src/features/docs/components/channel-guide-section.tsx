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
import {
  AlertTriangle,
  ArrowUpRight,
  Compass,
  Search,
  Star,
  X,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { AnimateInView } from '@/components/animate-in-view'
import { cn } from '@/lib/utils'

import {
  type AccentTone,
  type ChannelCategoryId,
  getChannelCategories,
} from '../data'

const STAR_SLOTS = [1, 2, 3, 4, 5] as const

const ACCENT_STYLES: Record<
  AccentTone,
  {
    topGlow: string
    tagBadge: string
    sectionDot: string
    highlightBadge: string
  }
> = {
  cyan: {
    topGlow: 'via-cyan-400/75',
    tagBadge:
      'border-cyan-500/30 bg-cyan-500/12 text-cyan-800 dark:border-cyan-400/35 dark:bg-cyan-400/12 dark:text-cyan-200',
    sectionDot: 'bg-cyan-500 shadow-[0_0_12px_rgba(6,182,212,0.7)]',
    highlightBadge:
      'border-cyan-500/25 bg-cyan-500/10 text-cyan-700 dark:text-cyan-300',
  },
  amber: {
    topGlow: 'via-amber-400/75',
    tagBadge:
      'border-amber-500/35 bg-amber-500/12 text-amber-800 dark:border-amber-400/35 dark:bg-amber-400/12 dark:text-amber-200',
    sectionDot: 'bg-amber-500 shadow-[0_0_12px_rgba(245,158,11,0.7)]',
    highlightBadge:
      'border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300',
  },
  violet: {
    topGlow: 'via-violet-400/75',
    tagBadge:
      'border-violet-500/30 bg-violet-500/12 text-violet-800 dark:border-violet-400/35 dark:bg-violet-400/12 dark:text-violet-200',
    sectionDot: 'bg-violet-500 shadow-[0_0_12px_rgba(139,92,246,0.7)]',
    highlightBadge:
      'border-violet-500/25 bg-violet-500/10 text-violet-700 dark:text-violet-300',
  },
  indigo: {
    topGlow: 'via-indigo-400/75',
    tagBadge:
      'border-indigo-500/30 bg-indigo-500/12 text-indigo-800 dark:border-indigo-400/35 dark:bg-indigo-400/12 dark:text-indigo-200',
    sectionDot: 'bg-indigo-500 shadow-[0_0_12px_rgba(99,102,241,0.7)]',
    highlightBadge:
      'border-indigo-500/25 bg-indigo-500/10 text-indigo-700 dark:text-indigo-300',
  },
  emerald: {
    topGlow: 'via-emerald-400/75',
    tagBadge:
      'border-emerald-500/30 bg-emerald-500/12 text-emerald-800 dark:border-emerald-400/35 dark:bg-emerald-400/12 dark:text-emerald-200',
    sectionDot: 'bg-emerald-500 shadow-[0_0_12px_rgba(16,185,129,0.7)]',
    highlightBadge:
      'border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
  },
  rose: {
    topGlow: 'via-rose-400/75',
    tagBadge:
      'border-rose-500/30 bg-rose-500/12 text-rose-800 dark:border-rose-400/35 dark:bg-rose-400/12 dark:text-rose-200',
    sectionDot: 'bg-rose-500 shadow-[0_0_12px_rgba(244,63,94,0.7)]',
    highlightBadge:
      'border-rose-500/25 bg-rose-500/10 text-rose-700 dark:text-rose-300',
  },
}

export function ChannelGuideSection() {
  const { t } = useTranslation()
  const [activeCategory, setActiveCategory] = useState<
    'all' | ChannelCategoryId
  >('all')
  const [query, setQuery] = useState('')

  const categories = useMemo(() => getChannelCategories(t), [t])
  const totalChannels = useMemo(
    () => categories.reduce((sum, cat) => sum + cat.items.length, 0),
    [categories]
  )

  const normalizedQuery = query.trim().toLowerCase()

  const visibleCategories = useMemo(() => {
    return categories
      .filter((cat) => activeCategory === 'all' || cat.id === activeCategory)
      .map((cat) => {
        if (!normalizedQuery) return cat
        const filteredItems = cat.items.filter(
          (item) =>
            item.tag.toLowerCase().includes(normalizedQuery) ||
            item.name.toLowerCase().includes(normalizedQuery) ||
            item.models.toLowerCase().includes(normalizedQuery) ||
            item.summary.toLowerCase().includes(normalizedQuery) ||
            (item.caveat && item.caveat.toLowerCase().includes(normalizedQuery))
        )
        return { ...cat, items: filteredItems }
      })
      .filter((cat) => cat.items.length > 0)
  }, [activeCategory, categories, normalizedQuery])

  return (
    <section
      id='channels'
      className='relative z-10 scroll-mt-20 px-5 py-12 sm:px-6 md:py-16'
    >
      <div className='mx-auto max-w-6xl'>
        <AnimateInView className='mb-7'>
          <div className='mb-3 inline-flex items-center gap-2 rounded-full border border-indigo-500/25 bg-indigo-500/10 px-3 py-1 text-xs font-semibold text-indigo-700 dark:border-violet-400/25 dark:bg-violet-400/10 dark:text-violet-300'>
            <Compass aria-hidden='true' className='size-3.5' />
            <span>{t('Live Channel Atlas')}</span>
          </div>
          <h2 className='text-2xl font-extrabold tracking-tight text-slate-900 sm:text-3xl dark:text-slate-50'>
            {t('Model & Channel Selection Directory')}
          </h2>
          <p className='mt-2 max-w-3xl text-sm leading-relaxed text-slate-600 sm:text-base dark:text-slate-400'>
            {t(
              'Synced with the currently active channels in Model Square. Whatever upstream a route uses, we label it honestly so you can balance prose, stability, and budget at a glance.'
            )}
          </p>
        </AnimateInView>

        {/* Filter Tabs + Instant Tag Search */}
        <div className='prophet-glass-panel mb-9 flex flex-col gap-3.5 rounded-2xl p-3.5 sm:p-4 lg:flex-row lg:items-center lg:justify-between'>
          <div
            role='tablist'
            aria-label={t('Filter model series')}
            className='flex flex-wrap items-center gap-1.5'
          >
            <button
              type='button'
              role='tab'
              aria-selected={activeCategory === 'all'}
              onClick={() => setActiveCategory('all')}
              className={cn(
                'inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-xs font-semibold transition-all sm:text-[13px]',
                activeCategory === 'all'
                  ? 'bg-gradient-to-r from-indigo-600 to-violet-600 text-white shadow-[0_4px_14px_-4px_rgba(124,58,237,0.65)]'
                  : 'text-slate-600 hover:bg-indigo-500/10 hover:text-slate-900 dark:text-slate-300 dark:hover:bg-violet-400/10 dark:hover:text-white'
              )}
            >
              <span>{t('All Series')}</span>
              <span
                className={cn(
                  'rounded-md px-1.5 py-0.2 font-mono text-[11px] tabular-nums',
                  activeCategory === 'all'
                    ? 'bg-white/20 text-white'
                    : 'bg-slate-500/10 text-slate-500 dark:bg-white/8 dark:text-slate-400'
                )}
              >
                {totalChannels}
              </span>
            </button>

            {categories.map((cat) => {
              const isSelected = activeCategory === cat.id
              return (
                <button
                  key={cat.id}
                  type='button'
                  role='tab'
                  aria-selected={isSelected}
                  onClick={() => setActiveCategory(cat.id)}
                  className={cn(
                    'inline-flex items-center gap-1.5 rounded-xl px-3 py-1.5 text-xs font-semibold transition-all sm:text-[13px]',
                    isSelected
                      ? 'bg-gradient-to-r from-indigo-600 to-violet-600 text-white shadow-[0_4px_14px_-4px_rgba(124,58,237,0.65)]'
                      : 'text-slate-600 hover:bg-indigo-500/10 hover:text-slate-900 dark:text-slate-300 dark:hover:bg-violet-400/10 dark:hover:text-white'
                  )}
                >
                  <span>{cat.tabLabel}</span>
                  <span
                    className={cn(
                      'rounded-md px-1.5 py-0.2 font-mono text-[11px] tabular-nums',
                      isSelected
                        ? 'bg-white/20 text-white'
                        : 'bg-slate-500/10 text-slate-500 dark:bg-white/8 dark:text-slate-400'
                    )}
                  >
                    {cat.items.length}
                  </span>
                </button>
              )
            })}
          </div>

          <div className='relative w-full lg:w-72'>
            <Search
              aria-hidden='true'
              className='pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2 text-slate-400'
            />
            <input
              type='text'
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              placeholder={t(
                'Filter prefix or model (e.g. MAXCC, pla, glm)...'
              )}
              aria-label={t('Filter prefix or model (e.g. MAXCC, pla, glm)...')}
              className='prophet-inner-panel h-9 w-full rounded-xl pr-8 pl-8.5 text-xs text-slate-900 placeholder:text-slate-400 focus:border-indigo-500/50 focus:outline-none dark:text-slate-100 dark:placeholder:text-slate-500 dark:focus:border-violet-400/50'
            />
            {query && (
              <button
                type='button'
                onClick={() => setQuery('')}
                aria-label={t('Clear search')}
                className='absolute top-1/2 right-2.5 -translate-y-1/2 rounded p-0.5 text-slate-400 hover:text-slate-700 dark:hover:text-slate-200'
              >
                <X className='size-3.5' />
              </button>
            )}
          </div>
        </div>

        {/* Empty filter state */}
        {visibleCategories.length === 0 ? (
          <div className='prophet-glass-panel rounded-2xl px-6 py-12 text-center'>
            <p className='text-sm font-medium text-slate-700 dark:text-slate-300'>
              {t('No matching channel tags or models found.')}
            </p>
            <button
              type='button'
              onClick={() => {
                setQuery('')
                setActiveCategory('all')
              }}
              className='mt-3 text-xs font-semibold text-indigo-600 hover:underline dark:text-violet-300'
            >
              {t('Reset filters')}
            </button>
          </div>
        ) : (
          <div className='space-y-12'>
            {visibleCategories.map((category) => {
              const style = ACCENT_STYLES[category.accent]

              return (
                <div key={category.id} className='space-y-5'>
                  {/* Category Header */}
                  <div className='flex flex-col gap-1.5 border-b border-indigo-500/12 pb-3.5 dark:border-violet-300/12'>
                    <div className='flex items-center gap-2.5'>
                      <span
                        aria-hidden='true'
                        className={cn(
                          'size-2.5 shrink-0 rounded-full',
                          style.sectionDot
                        )}
                      />
                      <h3 className='text-lg font-extrabold tracking-tight text-slate-900 sm:text-xl dark:text-slate-50'>
                        {category.title}
                      </h3>
                    </div>
                    <p className='text-xs leading-relaxed text-slate-600 sm:text-sm dark:text-slate-400'>
                      {category.subtitle}
                    </p>
                  </div>

                  {/* Multimodal Warning Banner */}
                  {category.warningBanner && (
                    <div className='flex items-start gap-3 rounded-2xl border border-rose-500/30 bg-rose-500/[0.08] p-4 text-xs sm:text-[13px]'>
                      <AlertTriangle
                        aria-hidden='true'
                        className='mt-0.5 size-4 shrink-0 text-rose-600 dark:text-rose-400'
                      />
                      <p className='leading-relaxed font-medium text-rose-900 dark:text-rose-200'>
                        {category.warningBanner}
                      </p>
                    </div>
                  )}

                  {/* Channel Bento Cards */}
                  <div className='grid grid-cols-1 gap-4 md:grid-cols-2'>
                    {category.items.map((item) => (
                      <article
                        key={item.id}
                        className={cn(
                          'prophet-bento-card relative flex flex-col overflow-hidden rounded-2xl p-5 sm:p-6',
                          category.items.length === 1 && 'md:col-span-2'
                        )}
                      >
                        <div
                          aria-hidden='true'
                          className={cn(
                            'absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent to-transparent',
                            style.topGlow
                          )}
                        />

                        {/* Card Top Meta Row */}
                        <div className='flex flex-wrap items-center justify-between gap-2'>
                          <div className='flex flex-wrap items-center gap-2'>
                            <span
                              className={cn(
                                'rounded-lg border px-2.5 py-0.5 font-mono text-xs font-bold tracking-tight',
                                style.tagBadge
                              )}
                            >
                              {item.tag}
                            </span>

                            <span className='rounded-md border border-indigo-500/15 bg-indigo-500/[0.06] px-2 py-0.5 text-[11px] font-semibold text-slate-700 dark:border-violet-300/15 dark:bg-white/[0.05] dark:text-slate-300'>
                              {item.billing}
                            </span>

                            {item.highlight && (
                              <span
                                className={cn(
                                  'rounded-md border px-2 py-0.5 text-[11px] font-semibold',
                                  style.highlightBadge
                                )}
                              >
                                {item.highlight}
                              </span>
                            )}
                          </div>

                          {/* Star Rating */}
                          <div
                            aria-label={`${item.stars} / 5`}
                            className='inline-flex items-center gap-0.5 text-amber-500 dark:text-amber-400'
                          >
                            {STAR_SLOTS.map((slot) => (
                              <Star
                                key={`${item.id}-star-${slot}`}
                                aria-hidden='true'
                                className={cn(
                                  'size-3.5',
                                  slot <= item.stars
                                    ? 'fill-current'
                                    : 'text-slate-300 dark:text-slate-700'
                                )}
                              />
                            ))}
                          </div>
                        </div>

                        {/* Title */}
                        <h4 className='mt-3.5 text-base font-bold text-slate-900 dark:text-slate-50'>
                          {item.name}
                        </h4>

                        {/* Summary */}
                        <p className='mt-2 flex-1 text-xs leading-relaxed text-slate-600 sm:text-[13px] dark:text-slate-300'>
                          {item.summary}
                        </p>

                        {/* Caveat Box */}
                        {item.caveat && (
                          <div className='mt-3.5 rounded-xl border border-amber-500/20 bg-amber-500/[0.06] px-3 py-2.5 text-xs leading-relaxed text-slate-700 dark:border-amber-400/20 dark:bg-amber-400/[0.06] dark:text-slate-300'>
                            <span className='font-semibold text-amber-700 dark:text-amber-300'>
                              {t('Note:')}
                            </span>{' '}
                            {item.caveat}
                          </div>
                        )}

                        {/* Representative Models + Jump to Model Square */}
                        <div className='mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-indigo-500/10 pt-3 text-xs dark:border-violet-300/10'>
                          <span className='line-clamp-1 font-mono text-[11px] text-slate-500 dark:text-slate-400'>
                            {item.models}
                          </span>
                          <Link
                            to='/pricing'
                            search={{ search: item.searchKeyword }}
                            className='inline-flex shrink-0 items-center gap-1 font-semibold text-indigo-600 transition-colors hover:text-indigo-500 dark:text-amber-300 dark:hover:text-amber-200'
                          >
                            <span>{t('View in Square')}</span>
                            <ArrowUpRight
                              aria-hidden='true'
                              className='size-3.5'
                            />
                          </Link>
                        </div>
                      </article>
                    ))}
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </div>
    </section>
  )
}
