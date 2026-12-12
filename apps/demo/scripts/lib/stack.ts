/**
 * The recorder's scratch stack (kb/runbooks/demo.md §5): a throwaway database on the dev Postgres, its own Redis
 * database index, an owletly-core on its own port in simulator mode with the in-process event bus (never the dev NATS
 * stream), and Vite dev servers of the console, ops and checkout pointed at it. While the recorder adds its sample
 * conversations (scenes.ts), a scratch owletly-brain runs on its own port with the brain package's fake model server
 * (`owletly_brain.fakellm`, no model at all) as its only LLM backend; the core is then restarted on the heuristic brain
 * for the walk. Every secret is random for the run and thrown away with it. `Stack.stop()` undoes all of it: processes
 * stopped, database dropped, Redis index flushed, temporary files removed. Nothing here touches the dev core (:8080),
 * the brain (:8090) or any other database.
 */
import { spawn, execFileSync, type ChildProcess } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { closeSync, existsSync, mkdtempSync, openSync, readFileSync, rmSync } from 'node:fs'
import { connect } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { PLACEHOLDER } from '../../src/fixtures.ts'

export const ROOT = join(import.meta.dirname, '../../../..')
export const CORE_DIR = join(ROOT, 'services/core')

export interface StackConfig {
  /** Scratch database name (dropped at the end). Default owletly_demo_rec. */
  db: string
  /** Redis database index (must be empty; flushed at the end). Default 13. */
  redisDb: number
  /** owletly-core's port. Default 8099. */
  corePort: number
  /** Vite dev server ports. */
  ports: { console: number; ops: number; checkout: number }
  /** The scratch owletly-brain's and its fake model server's ports (only while the scenes run). Default 8098, 8097. */
  brainPorts: { brain: number; model: number }
  /** Directory holding the `owletly` and `owletly-core` binaries; built into a temporary directory when unset. */
  binDir?: string
  log: (line: string) => void
}

export type AppName = keyof StackConfig['ports']

/** The brain package's virtualenv (`make -C services/brain venv`), or OWLETLY_DEMO_BRAIN_PYTHON. */
export const BRAIN_PYTHON = process.env.OWLETLY_DEMO_BRAIN_PYTHON || join(ROOT, 'services/brain/.venv/bin/python')
/** The model id the fake model server answers with (owletly_brain.fakellm's default). */
const FAKE_MODEL = 'fake-local-1'

const hex = (n: number) => randomBytes(n).toString('hex')

function sh(cmd: string, args: string[], opts: { cwd?: string; env?: NodeJS.ProcessEnv; input?: string } = {}): string {
  return execFileSync(cmd, args, { cwd: opts.cwd ?? ROOT, env: opts.env ?? process.env, input: opts.input, encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe'] })
}

/** psql on the dev Postgres (docker compose service `postgres`, the maintenance database). */
function psql(sql: string): string {
  return sh('docker', ['compose', 'exec', '-T', 'postgres', 'psql', '-U', 'owletly', '-d', 'postgres', '-v', 'ON_ERROR_STOP=1', '-Atc', sql])
}

function redis(index: number, ...args: string[]): string {
  return sh('docker', ['compose', 'exec', '-T', 'redis', 'redis-cli', '-n', String(index), ...args]).trim()
}

function portBusy(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const s = connect({ port, host: '127.0.0.1' })
    s.once('connect', () => {
      s.destroy()
      resolve(true)
    })
    s.once('error', () => resolve(false))
  })
}

async function waitFor(url: string, what: string, timeoutMs: number, proc?: ChildProcess, logFile?: string): Promise<void> {
  const until = Date.now() + timeoutMs
  let last = ''
  while (Date.now() < until) {
    if (proc && proc.exitCode !== null) break
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(2000) })
      if (res.ok) return
      last = `HTTP ${res.status}`
    } catch (err) {
      last = (err as Error).message
    }
    await new Promise((r) => setTimeout(r, 400))
  }
  const tail = logFile && existsSync(logFile) ? `\n--- ${logFile} (tail) ---\n${readFileSync(logFile, 'utf8').split('\n').slice(-25).join('\n')}` : ''
  throw new Error(`${what} did not come up at ${url} (${proc && proc.exitCode !== null ? `exited ${proc.exitCode}` : last})${tail}`)
}

function stopProcess(p: ChildProcess | undefined, graceMs = 20_000): Promise<void> {
  if (!p || p.exitCode !== null || p.pid === undefined) return Promise.resolve()
  return new Promise((resolve) => {
    const kill = (sig: NodeJS.Signals) => {
      try {
        // the whole process group: Vite's workers, esbuild and friends go too
        process.kill(-p.pid!, sig)
      } catch {
        try {
          p.kill(sig)
        } catch {
          /* already gone */
        }
      }
    }
    const t = setTimeout(() => kill('SIGKILL'), graceMs)
    p.once('exit', () => {
      clearTimeout(t)
      resolve()
    })
    kill('SIGTERM')
  })
}

export class Stack {
  readonly cfg: StackConfig
  readonly tmp: string
  /** The run's secrets and passwords (random, never written anywhere but this process's environment). */
  readonly secrets: { jwt: string; pepper: string; link: string; vault: string; seedPassword: string; brainKey: string; modelKey: string }
  private core?: ChildProcess
  private brain?: ChildProcess
  private model?: ChildProcess
  /** owletly-core's OWLETLY_BRAIN_URL: the scratch brain while it runs, else '' (the heuristic brain). */
  private brainUrl = ''
  private readonly vites = new Map<AppName, ChildProcess>()
  private dbCreated = false
  private redisUsed = false
  private bin = ''

  constructor(cfg: StackConfig) {
    this.cfg = cfg
    this.tmp = mkdtempSync(join(tmpdir(), 'owletly-demo-rec-'))
    this.secrets = {
      jwt: `demo-rec-jwt-${hex(24)}`,
      pepper: `demo-rec-pepper-${hex(24)}`,
      link: `demo-rec-link-${hex(24)}`,
      vault: randomBytes(32).toString('base64'),
      seedPassword: `Demo-${hex(16)}`,
      brainKey: `demo-rec-brain-${hex(24)}`,
      modelKey: `demo-rec-model-${hex(24)}`,
    }
  }

  get coreUrl(): string {
    return `http://127.0.0.1:${this.cfg.corePort}`
  }
  appUrl(app: AppName): string {
    return `http://127.0.0.1:${this.cfg.ports[app]}`
  }
  /**
   * Every origin of the stack, and the dev defaults owletly-core's settings carry (console :5173, ops :5174, checkout
   * :5175), with where each one lives on the demo site: links on them become links on the demo when scrubbed.
   */
  get origins(): [from: string, to: string][] {
    const at: [number, string][] = [
      [this.cfg.corePort, ''],
      [this.cfg.ports.checkout, ''],
      [this.cfg.ports.console, '/app'],
      [this.cfg.ports.ops, '/ops'],
      [5175, ''],
      [5173, '/app'],
      [5174, '/ops'],
    ]
    return at.flatMap(([port, path]) => ['127.0.0.1', 'localhost'].map((h): [string, string] => [`http://${h}:${port}`, `${PLACEHOLDER.origin}${path}`]))
  }

  /** owletly-core's environment for this run (OWLETLY_ENV=dev, simulators, in-process bus, its own Redis index). */
  env(): NodeJS.ProcessEnv {
    const keep = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('OWLETLY_')))
    const kb = join(this.tmp, 'kb')
    return {
      ...keep,
      OWLETLY_ENV: 'dev',
      OWLETLY_HTTP_ADDR: `127.0.0.1:${this.cfg.corePort}`,
      OWLETLY_DATABASE_URL: `postgres://owletly:owletly@localhost:55432/${this.cfg.db}?sslmode=disable`,
      OWLETLY_NATS_URL: '',
      OWLETLY_REDIS_URL: `redis://localhost:56379/${this.cfg.redisDb}`,
      OWLETLY_JWT_SECRET: this.secrets.jwt,
      OWLETLY_PII_PEPPER: this.secrets.pepper,
      OWLETLY_LINK_SECRET: this.secrets.link,
      OWLETLY_VAULT_KEY: this.secrets.vault,
      OWLETLY_SEED_PASSWORD: this.secrets.seedPassword,
      OWLETLY_INTEGRATIONS_MODE: 'simulator',
      OWLETLY_SIM_STATE_DIR: join(this.tmp, 'sim'),
      // the scratch brain while the scenes run (startBrain), else the heuristic fallback: never the shared brain on :8090
      OWLETLY_BRAIN_URL: this.brainUrl,
      OWLETLY_BRAIN_API_KEY: this.brainUrl ? this.secrets.brainKey : '',
      // an empty knowledge base: the demo never carries the internal KB (kb/runbooks/demo.md §6)
      OWLETLY_KB_DIR: kb,
      OWLETLY_PUBLIC_BASE_URL: this.appUrl('checkout'),
      OWLETLY_CORS_ORIGINS: (['console', 'ops', 'checkout'] as const).map((a) => this.appUrl(a)).join(','),
      OWLETLY_LOG_FORMAT: 'json',
      OWLETLY_LOG_LEVEL: 'warn',
      OWLETLY_WORKER_CONCURRENCY: '2',
      OWLETLY_SHUTDOWN_TIMEOUT: '5s',
    }
  }

  async preflight(): Promise<void> {
    const { db, redisDb, corePort, ports } = this.cfg
    if (!/^owletly_demo_[a-z0-9_]+$/.test(db)) throw new Error(`the scratch database must be named owletly_demo_<something>, got ${db}`)
    if (redisDb === 0) throw new Error('Redis index 0 is the dev stack’s: pick another one (OWLETLY_DEMO_REDIS_DB)')
    try {
      psql('select 1')
    } catch (err) {
      throw new Error(`the dev Postgres is not reachable through docker compose (make up): ${(err as Error).message}`, { cause: err })
    }
    const size = Number(redis(redisDb, 'DBSIZE'))
    if (size !== 0) throw new Error(`Redis index ${redisDb} holds ${size} keys: it is not a scratch index (OWLETLY_DEMO_REDIS_DB picks another)`)
    for (const port of [corePort, ...Object.values(ports), ...Object.values(this.cfg.brainPorts)]) if (await portBusy(port)) throw new Error(`port ${port} is in use`)
  }

  /** The owletly and owletly-core binaries: OWLETLY_DEMO_BIN_DIR, else a fresh `go build` into the temp directory. */
  binaries(): void {
    if (this.cfg.binDir) {
      for (const b of ['owletly', 'owletly-core']) if (!existsSync(join(this.cfg.binDir, b))) throw new Error(`${b} missing in ${this.cfg.binDir}`)
      this.bin = this.cfg.binDir
      this.cfg.log(`binaries: ${this.bin}`)
      return
    }
    this.bin = join(this.tmp, 'bin')
    this.cfg.log('building owletly and owletly-core (go build) …')
    sh('go', ['build', '-o', `${this.bin}/`, './cmd/owletly', './cmd/owletly-core'], { cwd: CORE_DIR })
  }

  /** Database, migrations and the dev seed (the "Dhaka Threads" shop, its staff, the platform operator, every module). */
  database(): void {
    const { db } = this.cfg
    psql(`DROP DATABASE IF EXISTS ${db} WITH (FORCE)`)
    psql(`CREATE DATABASE ${db}`)
    this.dbCreated = true
    this.redisUsed = true
    const env = this.env()
    this.cfg.log(`database ${db}: migrating …`)
    sh(join(this.bin, 'owletly'), ['migrate', 'up'], { cwd: CORE_DIR, env })
    this.cfg.log(`database ${db}: seeding …`)
    const out = sh(join(this.bin, 'owletly'), ['seed'], { cwd: CORE_DIR, env })
    this.cfg.log(out.split('\n')[0] ?? '')
  }

  async startCore(): Promise<void> {
    const log = join(this.tmp, 'core.log')
    const fd = openSync(log, 'a')
    this.core = spawn(join(this.bin, 'owletly-core'), ['--role=all'], { cwd: CORE_DIR, env: this.env(), stdio: ['ignore', fd, fd], detached: true })
    closeSync(fd)
    await waitFor(`${this.coreUrl}/healthz`, 'owletly-core', 60_000, this.core, log)
    this.cfg.log(`owletly-core on ${this.coreUrl}`)
  }

  /** Stops owletly-core and starts it again with the current environment (the brain it talks to changed). */
  async restartCore(): Promise<void> {
    await stopProcess(this.core)
    this.core = undefined
    await this.startCore()
  }

  /** Whether the scratch brain is up (the scenes' AI chats need it). */
  get brainRunning(): boolean {
    return this.brainUrl !== ''
  }

  /**
   * The brain package's fake model server and a scratch owletly-brain whose only LLM backend it is (the "selfhosted"
   * link of the chain), each on its own port with a random key; owletly-core started after this talks to that brain.
   * The fake server runs no model: asked to phrase a reply it returns the brain's own safe draft, so a conversation is
   * charged as an AI chat while every word in it is the brain's template (the same lever as the brain's tests). The
   * brain's environment is built from scratch: no provider key of this machine ever reaches it. Returns false (and
   * starts nothing) when the brain's virtualenv is missing.
   */
  async startBrain(): Promise<boolean> {
    if (!existsSync(BRAIN_PYTHON)) {
      this.cfg.log(`! no owletly-brain virtualenv at ${BRAIN_PYTHON} (make -C services/brain venv): the AI chat examples are skipped`)
      return false
    }
    const { brain, model } = this.cfg.brainPorts
    const brainDir = join(ROOT, 'services/brain')
    const base: NodeJS.ProcessEnv = { PATH: process.env.PATH, HOME: this.tmp, LANG: 'C.UTF-8', PYTHONDONTWRITEBYTECODE: '1', OWLETLY_ENV: 'dev' }
    const start = (name: string, args: string[], env: NodeJS.ProcessEnv): ChildProcess => {
      const fd = openSync(join(this.tmp, `${name}.log`), 'a')
      const p = spawn(BRAIN_PYTHON, args, { cwd: brainDir, env, stdio: ['ignore', fd, fd], detached: true })
      closeSync(fd)
      return p
    }
    this.model = start('fake-model', ['-m', 'owletly_brain.fakellm', '--host', '127.0.0.1', '--port', String(model), '--api-key', this.secrets.modelKey], base)
    await waitFor(`http://127.0.0.1:${model}/health`, 'the fake model server', 30_000, this.model, join(this.tmp, 'fake-model.log'))
    this.brain = start('brain', ['-m', 'owletly_brain'], {
      ...base,
      OWLETLY_BRAIN_HOST: '127.0.0.1',
      OWLETLY_BRAIN_PORT: String(brain),
      OWLETLY_BRAIN_LOG_LEVEL: 'WARNING',
      OWLETLY_BRAIN_API_KEY: this.secrets.brainKey,
      OWLETLY_BRAIN_LLM_PROVIDER: 'chain',
      OWLETLY_BRAIN_LLM_CHAIN: 'selfhosted',
      OWLETLY_BRAIN_SELFHOSTED_BASE_URL: `http://127.0.0.1:${model}/v1`,
      OWLETLY_BRAIN_SELFHOSTED_MODEL: FAKE_MODEL,
      OWLETLY_BRAIN_SELFHOSTED_API_KEY: this.secrets.modelKey,
      OWLETLY_BRAIN_EMBED_PROVIDER: 'hash',
      OWLETLY_BRAIN_STT_PROVIDER: 'none',
      OWLETLY_BRAIN_TTS_PROVIDER: 'none',
    })
    await waitFor(`http://127.0.0.1:${brain}/healthz`, 'the scratch owletly-brain', 60_000, this.brain, join(this.tmp, 'brain.log'))
    this.brainUrl = `http://127.0.0.1:${brain}`
    this.cfg.log(`scratch owletly-brain on ${this.brainUrl}, its fake model server on :${model} (no model)`)
    return true
  }

  /** Stops the scratch brain and its fake model server; owletly-core started after this uses the heuristic brain. */
  async stopBrain(): Promise<void> {
    await Promise.all([stopProcess(this.brain, 5000), stopProcess(this.model, 5000)])
    this.brain = this.model = undefined
    this.brainUrl = ''
  }

  async startVite(app: AppName): Promise<void> {
    const log = join(this.tmp, `vite-${app}.log`)
    const fd = openSync(log, 'a')
    const port = String(this.cfg.ports[app])
    const p = spawn(join(ROOT, 'node_modules/.bin/vite'), ['--port', port, '--strictPort', '--host', '127.0.0.1'], {
      cwd: join(ROOT, 'apps', app),
      env: { ...process.env, OWLETLY_API_URL: this.coreUrl, OWLETLY_WEB_META: 'off', BROWSER: 'none' },
      stdio: ['ignore', fd, fd],
      detached: true,
    })
    closeSync(fd)
    this.vites.set(app, p)
    await waitFor(`${this.appUrl(app)}/`, `the ${app} dev server`, 60_000, p, log)
    this.cfg.log(`${app} dev server on ${this.appUrl(app)}`)
  }

  /** Everything back as it was. Safe to call twice and after a failure at any step. */
  async stop(): Promise<void> {
    const errors: string[] = []
    await Promise.all([...this.vites.values()].map((p) => stopProcess(p, 5000)))
    this.vites.clear()
    await stopProcess(this.core)
    this.core = undefined
    await this.stopBrain()
    if (this.dbCreated) {
      try {
        psql(`DROP DATABASE IF EXISTS ${this.cfg.db} WITH (FORCE)`)
        this.dbCreated = false
        this.cfg.log(`database ${this.cfg.db} dropped`)
      } catch (err) {
        errors.push(`drop database ${this.cfg.db}: ${(err as Error).message}`)
      }
    }
    if (this.redisUsed) {
      try {
        redis(this.cfg.redisDb, 'FLUSHDB')
        this.redisUsed = false
        this.cfg.log(`Redis index ${this.cfg.redisDb} flushed`)
      } catch (err) {
        errors.push(`flush Redis index ${this.cfg.redisDb}: ${(err as Error).message}`)
      }
    }
    rmSync(this.tmp, { recursive: true, force: true })
    if (errors.length) throw new Error(`clean-up was incomplete:\n  ${errors.join('\n  ')}`)
  }
}
