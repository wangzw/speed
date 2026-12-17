import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  e2eImpersonationAdmin,
  e2eOrdinaryMember,
  e2eProgrammaticUser,
  e2eSystemTenantAdmin,
  e2eTenantAdmin,
  e2eTenantPolicies,
  e2eUnprovedTenantAdmin,
  writeDeployConfig,
  writeServerConfig,
  type ServerConfigInput,
} from './config'

vi.mock('./paths', async () => {
  const nodePath = await import('node:path')
  const nodeUrl = await import('node:url')
  const here = nodePath.dirname(nodeUrl.fileURLToPath(import.meta.url))
  return {
    E2E_CONFIG_TEMPLATE: nodePath.join(
      here,
      '..',
      '..',
      '..',
      'server',
      'e2e',
      'config.yaml',
    ),
    DEPLOY_CONFIG_TEMPLATE: nodePath.join(
      here,
      '..',
      '..',
      '..',
      'deploy',
      'fly.yaml.tmpl',
    ),
  }
})

const dirs: string[] = []

afterEach(async () => {
  const kept = dirs.splice(0)
  await Promise.all(kept.map((dir) => rm(dir, { recursive: true, force: true })))
})

type TemplateInput = Omit<ServerConfigInput, 'dir' | 'backendPort'>

async function rendered(input: TemplateInput): Promise<string> {
  const dir = await mkdtemp(join(tmpdir(), 'speed-e2e-config-'))
  dirs.push(dir)
  const config = await writeServerConfig({
    dir,
    backendPort: 41080,
    ...input,
  })
  return readFile(config.path, 'utf8')
}

function accountEntry(body: string, identifier: string): string {
  const needle = `    - identifier: ${JSON.stringify(identifier)}`
  const at = body.indexOf(needle)
  if (at === -1) {
    throw new Error(`the rendered configuration holds no account ${identifier}`)
  }
  const rest = body.slice(at + needle.length)
  const nextAt = rest.search(/^ {4}- identifier:/m)
  const end = nextAt === -1 ? body.length : at + needle.length + nextAt
  return body.slice(at, end)
}

describe('the e2e configuration', () => {
  it('renders one listener and moves every origin onto its port', async () => {
    const body = await rendered({})
    expect(body).toContain('    backend:\n      address: "127.0.0.1:41080"')
    expect(body).not.toContain('    ops:\n')
    expect(body).not.toContain('8080')
    expect(body).not.toContain('8083')
    expect(body.match(/"http:\/\/localhost:41080"/g)).toHaveLength(4)
  })

  it('keeps the enterprise SSO seams at the deployment defaults', async () => {
    const body = await rendered({})
    expect(body).toContain(
      '    allow-private-egress: false\n    dns-resolver: ""\n    oidc-ca-file: ""',
    )
    expect(body).toContain(
      '    - name: acme\n      admins:\n        - member\n        - operator@demo.test',
    )
    expect(body).not.toContain('globex')
  })

  it('points the enterprise SSO seams at the local fixtures on request', async () => {
    const caFile = '/tmp/speed-e2e-enterprise/ca.pem'
    const body = await rendered({
      ssoProvider: { dnsResolver: '127.0.0.1:5353', rootCAFile: caFile },
    })
    expect(body).toContain('    allow-private-egress: true')
    expect(body).toContain('    dns-resolver: "127.0.0.1:5353"')
    expect(body).toContain(`    oidc-ca-file: ${JSON.stringify(caFile)}`)
    expect(body).not.toContain('    allow-private-egress: false')
  })

  it('keeps the operator out of acme on the impersonation server', async () => {
    const body = await rendered({ seedImpersonation: true })
    expect(body).toContain(
      `    - name: acme\n      admins:\n        - ${e2eImpersonationAdmin.identifier}\n  members:`,
    )
    expect(body).not.toContain(`        - ${e2eOrdinaryMember.identifier}\n`)
    expect(body).toContain(
      `    - identifier: ${JSON.stringify(e2eImpersonationAdmin.identifier)}`,
    )
  })

  it('gives a tenant exactly the administrators the override names', async () => {
    const body = await rendered({
      seedTenantAdmin: true,
      seedUnprovedTenantAdmin: true,
      tenantAdmins: { acme: [e2eTenantAdmin.identifier] },
    })
    expect(body).toContain(
      `    - name: acme\n      admins:\n        - ${e2eTenantAdmin.identifier}\n  members:`,
    )
    expect(body).not.toContain(`        - ${e2eUnprovedTenantAdmin.identifier}\n`)
    expect(body).not.toContain(`        - ${e2eOrdinaryMember.identifier}\n`)
    expect(body).not.toContain('        - operator@demo.test\n')
  })

  it('seeds the tenant administrator as the tenant\'s only administrator', async () => {
    const body = await rendered({ seedTenantAdmin: true })
    expect(body).toContain(
      `    - name: acme\n      admins:\n        - ${e2eTenantAdmin.identifier}\n  members:`,
    )
    expect(body).toContain(
      `    - identifier: ${JSON.stringify(e2eTenantAdmin.identifier)}\n` +
        `      username: ${JSON.stringify(e2eTenantAdmin.username)}\n`,
    )
    const entry = accountEntry(body, e2eTenantAdmin.identifier)
    expect(entry).not.toContain('proved-email')
    expect(entry).not.toContain('platform-admin')
  })

  it('seeds the unproved-email administrator without a proof', async () => {
    const body = await rendered({ seedUnprovedTenantAdmin: true })
    expect(body).toContain(
      `    - name: acme\n      admins:\n        - ${e2eUnprovedTenantAdmin.identifier}\n  members:`,
    )
    const entry = accountEntry(body, e2eUnprovedTenantAdmin.identifier)
    expect(entry).toContain('username:')
    expect(entry).not.toContain('proved-email')
    expect(entry).not.toContain('platform-admin')
  })

  it('seeds a system tenant administrator outside the platform role', async () => {
    const body = await rendered({ seedSystemTenantAdmin: true })
    expect(body).toContain(
      `\n  system-admins:\n    - ${e2eSystemTenantAdmin.identifier}\n  members:\n`,
    )
    const entry = accountEntry(body, e2eSystemTenantAdmin.identifier)
    expect(entry).not.toContain('platform-admin')
  })

  it('keeps the protected tenant out of the seed', async () => {
    const body = await rendered({})
    expect(body).not.toContain('protected-acme')
    expect(body).not.toContain('protected-admin')
  })

  it('turns the periodic notice off when asked and changes nothing else', async () => {
    const withoutTempDir = (body: string): string =>
      body.replace(/speed-e2e-config-[A-Za-z0-9]+/g, 'speed-e2e-config-TEMP')
    const byDefault = withoutTempDir(await rendered({}))
    const explicitlyOn = withoutTempDir(
      await rendered({ periodicNotice: true }),
    )
    expect(explicitlyOn).toBe(byDefault)
    expect(byDefault).toContain('demo:\n  notification:\n    enabled: true')

    const off = withoutTempDir(await rendered({ periodicNotice: false }))
    expect(off).toContain('demo:\n  notification:\n    enabled: false')
    expect(off).not.toContain('demo:\n  notification:\n    enabled: true')
    expect(
      off.replace(
        'demo:\n  notification:\n    enabled: false',
        'demo:\n  notification:\n    enabled: true',
      ),
    ).toBe(byDefault)
  })

  it('carries the log carrier\'s configured verdict and the SAML switch', async () => {
    const body = await rendered({})
    expect(body).toContain('demo-notice-en')
    expect(body).toContain('state: approved')
    expect(body).not.toContain('demo-notice-zh')
    expect(body).toContain('    saml:\n      enabled: true')
  })

  it('holds the admission policy on at the platform layer on request', async () => {
    const body = await rendered({ platformRequireMFA: true })
    expect(body).toContain(
      '    - key: "tenant.admission.require-mfa"\n      value: "true"',
    )
    const without = await rendered({})
    expect(without).not.toContain('tenant.admission.require-mfa')
  })

  it('names the two tenant-facing policies and the platform-only namespaces', () => {
    expect(e2eTenantPolicies.namespace).toBe('tenant.admission')
    expect(e2eTenantPolicies.keys).toEqual([
      'tenant.admission.require-mfa',
      'tenant.admission.require-sso',
    ])
    for (const key of e2eTenantPolicies.keys) {
      expect(key.startsWith(`${e2eTenantPolicies.namespace}.`)).toBe(true)
    }
    for (const platformOnly of e2eTenantPolicies.platformOnlyNamespaces) {
      expect(e2eTenantPolicies.namespace).not.toMatch(
        new RegExp(`^${platformOnly.replace('.', '\\.')}(\\.|$)`),
      )
    }
  })

  it('keeps the authorize outbound seams at the deployment defaults', async () => {
    const body = await rendered({})
    expect(body).toContain(
      '          - http://127.0.0.1/callback\n    allow-loopback: false\n    root-ca-file: ""',
    )
    expect(body).toContain('      - id: e2e-cli')
  })

  it('rewrites the authorize outbound seams at their one anchor on request', async () => {
    const caFile = '/tmp/speed-e2e-client/ca.pem'
    const body = await rendered({
      authorizeProvider: { rootCAFile: caFile },
      seedProgrammaticUser: true,
    })
    // The workload block keeps the same pair at its own defaults; only the authorize block moves.
    expect(body).not.toContain(
      '          - http://127.0.0.1/callback\n    allow-loopback: false\n    root-ca-file: ""',
    )
    expect(body).toContain(
      `    allow-loopback: true\n    root-ca-file: ${JSON.stringify(caFile)}`,
    )
    expect(body.match(/^    allow-loopback: true$/gm)).toHaveLength(1)
    expect(body).toContain(
      `    - identifier: ${JSON.stringify(e2eProgrammaticUser.identifier)}`,
    )
  })

  it("registers the enterprise journey's second organization on request", async () => {
    const body = await rendered({
      ssoProvider: { dnsResolver: '127.0.0.1:5353', rootCAFile: '/tmp/ca.pem' },
    })
    expect(body).toContain(
      '    - name: globex\n      admins:\n        - operator@demo.test',
    )
    expect(body.match(/^    - name: globex$/gm)).toHaveLength(1)
  })
})

describe('the deployment configuration', () => {
  it('renders every placeholder, the Turnstile action included', async () => {
    const volume = await mkdtemp(join(tmpdir(), 'speed-e2e-deploy-'))
    dirs.push(volume)
    const config = await writeDeployConfig({
      volume,
      backendPort: 41081,
      opsPort: 41082,
    })
    const body = await readFile(config.path, 'utf8')
    expect(body).not.toMatch(/__[A-Z][A-Z0-9_]*__/)
    expect(body).toContain('    action: "login"')
  })
})
