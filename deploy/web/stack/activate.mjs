#!/usr/bin/env node
/**
 * The web stack, step 2 (compose.yml `configure`, in a pinned Node image with no network): points the release that
 * stage.sh staged at the API with deploy/web/configure.mjs (kb/runbooks/web-hosting.md §3.3), checks that nothing would
 * still change (`--check`), pins each app's files to this release (hosts/<app>/root.caddy), then makes it current in
 * one rename and prunes old releases. The edge imports current/hosts/<app>/site.caddy and then root.caddy, so each
 * Caddy load serves one release's files with that release's headers: until web.sh reloads Caddy after the rename the
 * previous release is still served whole (its files and its header policy), never the new files under the old policy
 * (review of batch T5). /apps/<app> → current/srv/<app> stays for anything that reads the volume by app name.
 *
 *   console    --api-url OWLETLY_WEB_API_URL (cross-origin: the API's own origin)
 *   checkout   --api-url OWLETLY_WEB_CHECKOUT_API_URL ('' = this page's origin, behind the API's edge in the local
 *              layout; the API's origin on a server of its own)
 *   ops        --api-url '' (same-origin only, A-13: the edge in front of it routes /ops, /v1 and /public)
 *   every app  --console-url, --site-url, --checkout-url (the cross-app links, owletly-config.json)
 *
 * The site (apps/site) has no script and no runtime file: it is served as built.
 */
import { execFileSync } from 'node:child_process'
import { existsSync, lstatSync, readFileSync, readdirSync, renameSync, rmSync, symlinkSync, unlinkSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const ROOT = process.env.OWLETLY_WEB_APPS_DIR || '/apps'
const CONFIGURE = process.env.OWLETLY_WEB_CONFIGURE || '/stack/configure.mjs'
/** Where the edge mounts the apps volume (compose.yml `edge`): the pinned roots are paths there, not under ROOT. */
const SERVED = '/srv/owletly'
/** The releases kept besides the current one (a rollback is `web.sh deploy <older tag>`, which stages again). The
 * previous one must survive until Caddy has reloaded onto the new one, which it does unless four releases in a row
 * are made current without a reload (web.sh exits non-zero when a reload fails). */
const KEEP = 3
const APPS = ['site', 'console', 'ops', 'checkout']

const env = (name, fallback) => {
  const v = process.env[name]
  if (v === undefined) {
    if (fallback !== undefined) return fallback
    throw new Error(`activate: ${name} is not set (run deploy/web/stack/web.sh)`)
  }
  return v
}

const id = readFileSync(join(ROOT, 'staged'), 'utf8').trim()
if (!/^[A-Za-z0-9._-]+$/.test(id) || !existsSync(join(ROOT, 'releases', id))) throw new Error(`activate: no staged release ${JSON.stringify(id)}`)
const rel = join(ROOT, 'releases', id)
const links = ['--console-url', env('OWLETLY_WEB_CONSOLE_URL'), '--site-url', env('OWLETLY_WEB_SITE_URL'), '--checkout-url', env('OWLETLY_WEB_CHECKOUT_URL')]
const apis = { console: env('OWLETLY_WEB_API_URL'), checkout: env('OWLETLY_WEB_CHECKOUT_API_URL', ''), ops: '' }

for (const [app, api] of Object.entries(apis)) {
  const dist = join(rel, 'srv', app)
  const hosts = join(rel, 'hosts', app)
  execFileSync(process.execPath, [CONFIGURE, dist, '--api-url', api, ...links, '--hosts', hosts], { stdio: 'inherit' })
  // what is served must be exactly what a build against that API writes: configure.mjs --check exits 1 otherwise
  execFileSync(process.execPath, [CONFIGURE, dist, '--hosts', hosts, '--check'], { stdio: ['ignore', 'ignore', 'inherit'] })
  console.log(`activate: ${app} → API ${api || '(this origin)'}`)
}

// The release's own files, pinned: imported after site.caddy, this root replaces its /srv/owletly/<app> (a later
// `root *` wins in Caddy), which would follow `current` the moment it is renamed, before Caddy reads the new headers.
for (const app of APPS) {
  writeFileSync(
    join(rel, 'hosts', app, 'root.caddy'),
    `# written by deploy/web/stack/activate.mjs: release ${id}'s own files, read with its site.caddy at each Caddy load\n\troot * ${SERVED}/releases/${id}/srv/${app}\n`,
  )
}

/** Replaces (or creates) the symbolic link `path` → `target` in one rename, so no request ever sees it missing. */
function relink(path, target) {
  const tmp = `${path}.next`
  rmSync(tmp, { force: true })
  symlinkSync(target, tmp)
  renameSync(tmp, path)
}

relink(join(ROOT, 'current'), join('releases', id))
for (const app of APPS) {
  const p = join(ROOT, app)
  let isLink = false
  try {
    isLink = lstatSync(p).isSymbolicLink()
  } catch {
    // not there yet: the first release
  }
  if (!isLink) relink(p, join('current', 'srv', app))
}
unlinkSync(join(ROOT, 'staged'))
console.log(`activate: release ${id} is current`)

const old = readdirSync(join(ROOT, 'releases'))
  .filter((r) => r !== id)
  .sort()
  .reverse()
for (const r of old.slice(KEEP)) rmSync(join(ROOT, 'releases', r), { recursive: true, force: true })
