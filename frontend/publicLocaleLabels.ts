// Public views share a few labels with the administration UI. Export only the
// referenced labels into the public language bundle, from the same translations.
import { readFileSync, readdirSync } from 'node:fs'
import { join, resolve } from 'node:path'
import type { Plugin } from 'vite'
import zh from './src/i18n/locales/zh/admin'
import en from './src/i18n/locales/en/admin'

export function publicLocaleLabels(): Plugin {
  const prefix = 'virtual:onebridge-shared-labels/'
  const root = resolve(__dirname, 'src')
  const folders = ['views/user','views/public','views/auth','components/common','components/layout','components/modelPlaza','components/channels','components/charts','components/payment','components/keys','components/user','components/auth']
  return {
    name: 'onebridge-public-locale-labels',
    resolveId(id) { if (id.startsWith(prefix)) return '\0' + id },
    load(id) {
      if (!id.startsWith('\0'+prefix)) return
      const lang = id.slice(1+prefix.length)
      const source = lang === 'zh' ? zh : en
      const files = [join(root, 'views/ModelPlazaView.vue')]
      for (const folder of folders) {
        const base = join(root, folder)
        for (const name of readdirSync(base, {recursive:true, encoding:'utf8'})) {
          if (name.endsWith('.vue') && !['PaymentProviderDialog.vue','ProviderCard.vue','PaymentProviderList.vue'].includes(name)) files.push(join(base,name))
        }
      }
      type Labels = { [key: string]: string | Labels }
      const labels: Labels = {}
      const keys = new Set(['users.roles','users.columnSettings'])
      for (const file of files) {
        this.addWatchFile(file)
        const text = readFileSync(file,'utf8')
        for (const match of text.matchAll(/(?:\$?t|te)\(['"`]admin\.([\w.]+)/g)) keys.add(match[1].replace(/\.$/,''))
      }
      for (const key of keys) {
        const path = key.split('.')
        let value: string | Labels | undefined = source as unknown as Labels
        for (const part of path) value = typeof value === 'object' ? value[part] : undefined
        if (value === undefined) continue
        let target = labels
        for (const part of path.slice(0,-1)) {
          target[part] ??= {}
          target = target[part] as Labels
        }
        target[path[path.length-1]] = value
      }
      // These entries intentionally reuse admin translation keys in older views.
      // Apply public terminology only to the copied values, including nested labels.
      const publicNames: Record<string, string> = lang === 'zh'
        ? { '分组': '服务方案', '分组使用分布': '各方案用量', '无分组': '未指定方案', '全部分组': '全部方案' }
        : { Group: 'Plan', Groups: 'Plans', 'No group': 'No plan', 'All groups': 'All plans', 'Group distribution': 'Plan usage' }
      return 'export default ' + JSON.stringify(labels, (_key, text) =>
        typeof text === 'string' ? (publicNames[text] ?? text) : text)
    }
  }
}
