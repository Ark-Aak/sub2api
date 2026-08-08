import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const directory = dirname(fileURLToPath(import.meta.url))
const sidebarSource = readFileSync(resolve(directory, '../AppSidebar.vue'), 'utf8')
const headerSource = readFileSync(resolve(directory, '../AppHeader.vue'), 'utf8')
const routerSource = readFileSync(resolve(directory, '../../../router/index.ts'), 'utf8')

describe('balance package navigation surfaces', () => {
  it('adds the user page to the shared self navigation without a payment feature gate', () => {
    expect(sidebarSource).toContain("{ path: '/balance-packages', label: t('nav.myBalancePackages'), icon: CreditCardIcon, hideInSimpleMode: true }")
  })

  it('mounts the header summary for authenticated users', () => {
    expect(headerSource).toContain('<BalancePackageSummaryMini v-if="user" :user-id="user.id" />')
  })

  it('declares an authenticated route that remains viewable when payments are disabled', () => {
    const routeStart = routerSource.indexOf("path: '/balance-packages'")
    const routeDeclaration = routerSource.slice(
      routeStart,
      routerSource.indexOf("path: '/purchase'", routeStart),
    )
    expect(routeDeclaration).toContain("name: 'BalancePackages'")
    expect(routeDeclaration).toContain('requiresAuth: true')
    expect(routeDeclaration).not.toContain('requiresPayment')
  })
})
