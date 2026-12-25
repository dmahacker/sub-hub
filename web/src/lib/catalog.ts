// Services that can be picked by name. Their domains come from public rule lists
// that the server downloads and keeps up to date.
import { newId } from './format'
import { addCategory, addSection, enableCategory, setTargets } from './overlay'
import type { Category, Config, Target, View } from './types'

export interface Service {
  id: string // name of the list
  name: string
  group: Group
  popular?: boolean
  words?: string // other names people search for
  wide?: number // lists that contain other services go below those, widest last
  files?: string[] // lists in the base rules that are the same service
  rules?: string[] // what the list lacks
}

export const GROUPS = ['影音', 'AI', '社交', '开发', '游戏', '办公', '搜索', '购物支付', '新闻', '其他'] as const
export type Group = (typeof GROUPS)[number]

const list = (group: Group, ...items: ([string, string?, Partial<Service>?])[]): Service[] =>
  items.map(([id, name = id, more]) => ({ id, name, group, ...more }))
const popular = true

export const SERVICES: Service[] = [
  ...list('影音',
    ['YouTube', 'YouTube', { popular, words: '油管', wide: 1 }], ['Netflix', 'Netflix', { popular, words: '奈飞 网飞' }], ['Disney', 'Disney+', { popular, words: '迪士尼' }],
    ['Spotify', 'Spotify', { popular, words: '声田' }], ['TikTok', 'TikTok', { popular, words: '抖音国际版' }], ['HBO', 'HBO Max'], ['PrimeVideo', 'Prime Video', { words: '亚马逊 amazon' }],
    ['AppleTV', 'Apple TV+', { words: '苹果' }], ['AppleMusic', 'Apple Music', { words: '苹果音乐' }], ['YouTubeMusic', 'YouTube Music', { words: '油管音乐' }], ['Hulu'], ['Twitch'], ['DAZN'],
    ['Bahamut', '巴哈姆特', { words: '动画疯 bahamut' }], ['BiliBili', '哔哩哔哩', { words: 'b站 bilibili', files: ['BilibiliHMT.list'] }], ['AbemaTV', 'ABEMA'], ['Niconico'], ['Emby'],
    ['SoundCloud'], ['TIDAL'], ['Vimeo'], ['Dailymotion'], ['ParamountPlus', 'Paramount+'], ['Peacock'], ['DiscoveryPlus', 'Discovery+'], ['Viki'], ['iQIYIIntl', '爱奇艺国际版', { words: 'iqiyi' }],
    ['WeTV', 'WeTV', { words: '腾讯视频国际版' }], ['myTVSUPER', 'myTV SUPER'], ['ViuTV', 'Viu'], ['KKTV']),
  ...list('AI',
    ['OpenAI', 'ChatGPT', { popular, words: 'openai gpt sora' }], ['Claude', 'Claude', { popular, words: 'anthropic', rules: ['DOMAIN-SUFFIX,claude.com', 'DOMAIN-SUFFIX,claudeusercontent.com'] }],
    ['Gemini', 'Gemini', { popular, words: 'google 谷歌 bard' }], ['Copilot', 'Copilot', { words: '微软 microsoft', wide: 1 }], ['Civitai', 'Civitai', { words: '模型' }]),
  ...list('社交',
    ['Telegram', 'Telegram', { popular, words: '电报 tg' }], ['Twitter', 'X（Twitter）', { popular, words: '推特' }], ['Discord', 'Discord', { popular }], ['Facebook', 'Facebook', { words: '脸书 meta', wide: 1 }],
    ['Instagram', 'Instagram', { words: 'ins' }], ['Whatsapp', 'WhatsApp'], ['Line', 'LINE'], ['Reddit'], ['Threads'], ['LinkedIn', 'LinkedIn', { words: '领英' }], ['Pinterest'], ['Tumblr'],
    ['Snap', 'Snapchat'], ['KakaoTalk'], ['Clubhouse'], ['Patreon'], ['Pixiv', 'Pixiv', { words: 'p站' }]),
  ...list('开发',
    ['GitHub', 'GitHub', { popular, wide: 1 }], ['GitLab'], ['Docker'], ['Npmjs', 'npm'], ['Python', 'Python / PyPI', { words: 'pip' }], ['Jetbrains', 'JetBrains'], ['Cloudflare'], ['Vercel'],
    ['Stackexchange', 'Stack Overflow'], ['DigitalOcean'], ['Figma']),
  ...list('游戏',
    ['Steam', 'Steam', { popular }], ['Epic'], ['PlayStation', 'PlayStation', { words: 'sony 索尼 psn' }], ['Xbox'], ['Nintendo', '任天堂', { words: 'nintendo switch' }], ['EA'],
    ['Blizzard', '暴雪', { words: 'blizzard 战网' }], ['Riot', 'Riot', { words: '拳头 英雄联盟' }], ['Rockstar'], ['HoYoverse', '米哈游国际服', { words: 'hoyoverse 原神' }], ['Supercell'], ['Garena'], ['Gog', 'GOG']),
  ...list('办公',
    ['Notion', 'Notion', { popular }], ['Slack'], ['Teams', 'Microsoft Teams'], ['OneDrive', 'OneDrive', { words: '微软云盘' }], ['GoogleDrive', 'Google Drive', { words: '谷歌云盘' }], ['Dropbox'], ['MEGA'],
    ['PikPak'], ['Atlassian', 'Jira / Atlassian'], ['Salesforce'], ['Zendesk'], ['Intercom'], ['Protonmail', 'Proton Mail'], ['Zoho'], ['TeamViewer']),
  ...list('搜索',
    ['Google', 'Google', { popular, words: '谷歌', wide: 2 }], ['Bing', 'Bing', { words: '必应' }], ['Duckduckgo', 'DuckDuckGo'], ['Yandex'], ['Wikipedia', '维基百科', { words: 'wikipedia wiki' }], ['Scholar', '学术网站', { words: 'scholar 论文', wide: 1 }]),
  ...list('购物支付',
    ['PayPal', 'PayPal', { popular }], ['Stripe'], ['Amazon', '亚马逊', { words: 'amazon aws', wide: 2 }], ['eBay'], ['Shopee', 'Shopee', { words: '虾皮' }], ['Shopify'], ['Nike'], ['Binance', '币安', { words: 'binance' }],
    ['OKX', '欧易 OKX'], ['Cryptocurrency', '加密货币', { words: 'crypto 交易所', wide: 1 }], ['TigerFintech', '老虎证券']),
  ...list('新闻', ['BBC'], ['CNN'], ['NYTimes', '纽约时报', { words: 'nytimes' }], ['Bloomberg', '彭博', { words: 'bloomberg' }]),
  ...list('其他',
    ['Apple', '苹果', { words: 'apple icloud', wide: 2 }], ['Microsoft', '微软', { words: 'microsoft windows', wide: 2 }], ['Speedtest', 'Speedtest 测速'], ['Duolingo', '多邻国', { words: 'duolingo' }], ['Imgur'], ['Wordpress', 'WordPress']),
]

export const serviceURL = (id: string) => `https://raw.githubusercontent.com/blackmatrix7/ios_rule_script/master/rule/Clash/${id}/${id}.list`

export function searchServices(q: string): Service[] {
  const text = q.trim().toLowerCase()
  return SERVICES.filter((s) => `${s.name} ${s.id} ${s.words ?? ''}`.toLowerCase().includes(text))
}

/** The category a service already has: one that consists of its list alone, or
 * that carries its name. */
export function categoryOf(s: Service, v: View): Category | undefined {
  const names = [`${s.id}.list`, ...(s.files ?? [])].map((x) => x.toLowerCase())
  return v.categories.find((c) => {
    if (c.name === s.name) return true
    const files = v.sections.filter((x) => x.category === c.name && (x.url || !x.origin)).map((x) => x.url.split('/').pop()!.toLowerCase())
    return files.length > 0 && files.every((f) => names.includes(f))
  })
}

/** Sends services to a target. New ones become categories that go before the
 * base rules, below single sites the user added. */
export function addServices(c: Config, layer: string, picked: Service[], target: Target, v: View, order: string[]): Config {
  const wide = new Map(SERVICES.map((s) => [serviceURL(s.id), s.wide ?? 0]))
  const at = v.sections.filter((s) => order.includes(s.id)).map(({ id, url, origin }) => ({ id, url, origin }))
  for (const s of picked) {
    const there = categoryOf(s, v)
    if (there) {
      c = setTargets(c, layer, [there.name], target)
      continue
    }
    const id = newId('own:')
    const url = serviceURL(s.id)
    const found = at.findIndex((x) => !x.origin || (x.url && (wide.get(x.url) ?? 0) >= (s.wide ?? 0)))
    const next = found < 0 ? at.length : found
    const name = c.lines.some((l) => l.name === s.name) ? `${s.name} 服务` : s.name // lines and categories share their names
    c = addCategory(enableCategory(c, layer, name), layer, name, target)
    c = addSection(c, layer, { id, category: name, url, ...(s.rules ? { rules: s.rules } : {}), ...(at[next] ? { before: at[next].id } : {}) })
    at.splice(next, 0, { id, url, origin: layer })
  }
  return c
}

/** Sends what a rule file lists to a target, above the rule library and other
 * files but below single sites. */
export function addFile(c: Config, layer: string, name: string, url: string, target: Target, v: View, order: string[]): Config {
  const next = v.sections.find((s) => order.includes(s.id) && (!s.origin || s.url))
  c = v.categories.some((x) => x.name === name) ? setTargets(c, layer, [name], target) : addCategory(enableCategory(c, layer, name), layer, name, target)
  return addSection(c, layer, { id: newId('own:'), category: name, url, ...(next ? { before: next.id } : {}) })
}
