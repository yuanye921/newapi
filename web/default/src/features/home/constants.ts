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
export interface ProphetEndpointItem {
  id: string
  labelKey: string
  url: string
  dotClass: string
  hoverBorderClass: string
  hoverBtnClass: string
}

export interface ProphetQqGroupItem {
  id: string
  nameKey: string
  number: string
  descKey: string
  hoverBorderClass: string
  answerLabelKey?: string
  answerValue?: string
}

export const PROPHET_EXTERNAL_LINKS = {
  BALANCE_CHECKER: 'https://balance-checker.yuyanjia.top',
  TV_HUB: 'https://hub.yuyanjia.top',
} as const

export const PROPHET_ENDPOINTS: readonly ProphetEndpointItem[] = [
  {
    id: 'hk',
    labelKey: 'Hong Kong Server',
    url: 'https://api.yuyanjia.top/v1',
    dotClass: 'bg-blue-400 shadow-[0_0_8px_rgba(96,165,250,0.75)]',
    hoverBorderClass: 'hover:border-blue-400/40',
    hoverBtnClass: 'hover:border-blue-400/45 hover:text-blue-500 dark:hover:text-blue-400',
  },
  {
    id: 'bj',
    labelKey: 'Beijing Server',
    url: 'https://82.156.90.32:3010/v1',
    dotClass: 'bg-amber-400 shadow-[0_0_8px_rgba(251,191,36,0.75)]',
    hoverBorderClass: 'hover:border-amber-400/40',
    hoverBtnClass: 'hover:border-amber-400/45 hover:text-amber-600 dark:hover:text-amber-400',
  },
] as const

export const PROPHET_QQ_GROUPS: readonly ProphetQqGroupItem[] = [
  {
    id: 'api-exclusive',
    nameKey: 'API Users Exclusive',
    number: '1108815785',
    descKey: 'API Q&A and after-sales support',
    hoverBorderClass: 'hover:border-amber-500/35',
    answerLabelKey: 'Entry answer:',
    answerValue: '本杰驴',
  },
  {
    id: 'game-general',
    nameKey: 'General Gaming Group',
    number: '916210704',
    descKey: 'Interactive fiction chat, update requests, and community hangout.',
    hoverBorderClass: 'hover:border-blue-500/35',
  },
  {
    id: 'announcement-muted',
    nameKey: 'Muted Announcement Group',
    number: '335680410',
    descKey: 'Receives dual-track update broadcasts for games and API only.',
    hoverBorderClass: 'hover:border-violet-500/35',
  },
] as const
