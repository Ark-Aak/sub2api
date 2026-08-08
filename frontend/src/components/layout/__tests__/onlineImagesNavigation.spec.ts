import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const directory = dirname(fileURLToPath(import.meta.url))
const sidebarSource = readFileSync(resolve(directory, '../AppSidebar.vue'), 'utf8')
const routerSource = readFileSync(resolve(directory, '../../../router/index.ts'), 'utf8')

describe('online image navigation', () => {
  it('adds the online image workspace to shared user navigation', () => {
    expect(sidebarSource).toContain("{ path: '/online-images', label: t('nav.onlineImage'), icon: OnlineImageIcon, hideInSimpleMode: true }")
  })

  it('declares an authenticated online image route', () => {
    const routeStart = routerSource.indexOf("path: '/online-images'")
    const routeDeclaration = routerSource.slice(routeStart, routerSource.indexOf("path: '/usage'", routeStart))
    expect(routeStart).toBeGreaterThan(0)
    expect(routeDeclaration).toContain("name: 'OnlineImages'")
    expect(routeDeclaration).toContain('requiresAuth: true')
    expect(routeDeclaration).toContain("titleKey: 'onlineImage.title'")
  })
})
