/**
 * The recorder's scratch stack (kb/runbooks/demo.md §5): a throwaway database on the dev Postgres, its own Redis
 * database index, an owletly-core on its own port in simulator mode with the in-process event bus (never the dev NATS
 * stream), and Vite dev servers of the console, ops and checkout pointed at it. While the recorder adds its sample
 * conversations (scenes.ts), a scratch owletly-brain runs on its own port with the brain package's fake model server
 * (`owletly_brain.fakellm`, no model at all) as its only LLM backend; the core is then restarted on the heuristic brain
 * for the walk. With OWLETLY_DEMO_LLM=gemma the brain's model is a real one instead: Gemma 4 E2B (the founders' launch
 * choice) from deploy/ai/models, served by llama.cpp's own server that is already on the machine (a `llama-server`
 * binary, or the pinned llama.cpp image already pulled for deploy/ai: nothing is ever downloaded), on loopback only,
 * warmed up with the brain's own prompts before the first customer writes (`useFakeModel` swaps it for the fake model
 * server when its AI chats fail). Every secret is random for the run and thrown away with it. `Stack.stop()` undoes all of it: processes and the model
 * container stopped, database dropped, Redis index flushed, temporary files removed. Nothing here touches the dev core
 * (:8080), the brain (:8090) or any other database or container.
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

/** OWLETLY_DEMO_LLM=gemma: the model file (deploy/ai/profiles/vps-16gb.env) and the name llama.cpp serves it under. */
export const GEMMA_FILE = 'gemma-4-E2B-it-Q4_0.gguf'
const LOCAL_MODEL = 'owletly-local'
/** The llama.cpp image deploy/ai/compose.ai.yml pins; used only when it is already pulled (`docker run --pull never`). */
const LLAMA_IMAGE = process.env.OWLETLY_LLM_IMAGE || 'ghcr.io/ggml-org/llama.cpp:server-v1.1.1'

/**
 * The brain's own warm-up (owletly_brain.scorecard.warm_up, as its scorecard runs it): both system prompts the brain
 * sends (understanding a message, phrasing a reply) asked once, so llama.cpp holds them in its prompt cache and the
 * first customer turn only reads its own few lines within the brain's 12-second reply deadline. Run with the brain's
 * environment and a long timeout of its own.
 */
export const BRAIN_WARM_UP = `
import asyncio
from owletly_brain.config import Settings
from owletly_brain.providers.chain import llm_scope
from owletly_brain.providers.llm import build_llm_provider
from owletly_brain.scorecard import warm_up

async def main():
    settings = Settings.from_env()
    with llm_scope("eval", "eval"):
        await warm_up(build_llm_provider(settings), 1, settings.llm_reply_prompt)

asyncio.run(main())
`

/** Which model phrases the AI chat examples: the brain's fake model server (no model), or Gemma (a real one). */
export type DemoLlm = 'fake' | 'gemma'

/** OWLETLY_DEMO_LLM as a DemoLlm ('' or unset: fake); anything else is refused. */
export function demoLlm(value: string | undefined): DemoLlm {
  const v = (value ?? '').trim().toLowerCase()
  if (v === '' || v === 'fake' || v === 'off') return 'fake'
  if (v === 'gemma') return 'gemma'
  throw new Error(`OWLETLY_DEMO_LLM must be gemma (or unset), got ${value}`)
}

/** A llama.cpp server binary on this machine: OWLETLY_DEMO_LLAMA_SERVER, else `llama-server` on the PATH. */
function llamaServerBinary(): string | null {
  if (process.env.OWLETLY_DEMO_LLAMA_SERVER) return existsSync(process.env.OWLETLY_DEMO_LLAMA_SERVER) ? process.env.OWLETLY_DEMO_LLAMA_SERVER : null
  for (const dir of (process.env.PATH ?? '').split(':')) if (dir && existsSync(join(dir, 'llama-server'))) return join(dir, 'llama-server')
  return null
}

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

/** A command to its end within `timeoutMs` (then killed); rejects with the tail of its output when it fails. */
function run(cmd: string, args: string[], opts: { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number }): Promise<void> {
  return new Promise((resolve, reject) => {
    const p = spawn(cmd, args, { cwd: opts.cwd, env: opts.env, stdio: ['ignore', 'pipe', 'pipe'] })
    let out = ''
    const keep = (b: Buffer) => (out = (out + b.toString('utf8')).slice(-2000))
    p.stdout?.on('data', keep)
    p.stderr?.on('data', keep)
    const t = setTimeout(() => p.kill('SIGKILL'), opts.timeoutMs)
    p.once('error', (err) => {
      clearTimeout(t)
      reject(err)
    })
    p.once('exit', (code, signal) => {
      clearTimeout(t)
      if (code === 0) resolve()
      else reject(new Error(`${signal ? `killed (${signal}, over ${opts.timeoutMs / 1000} s)` : `exit ${code}`}: ${out.trim().split('\n').slice(-3).join(' / ')}`))
    })
  })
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
  /** The llama.cpp container of OWLETLY_DEMO_LLM=gemma (when it runs from the image rather than a binary). */
  private llmContainer = ''
  /** Which model the scratch brain uses while it runs. */
  llm: DemoLlm = 'fake'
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
   * charged as an AI chat while every word in it is the brain's template (the same lever as the brain's tests). With
   * `llm` 'gemma' the selfhosted backend is Gemma on llama.cpp instead (startGemma; the brain's guardrails stay on, as
   * in production), and the fake server is the fallback when Gemma cannot start. The brain's environment is built from
   * scratch: no provider key of this machine ever reaches it. Returns false (and starts nothing) when the brain's
   * virtualenv is missing.
   */
  async startBrain(llm: DemoLlm = 'fake'): Promise<boolean> {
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
    this.llm = llm === 'gemma' && (await this.startGemma(model)) ? 'gemma' : 'fake'
    if (this.llm === 'fake') {
      this.model = start('fake-model', ['-m', 'owletly_brain.fakellm', '--host', '127.0.0.1', '--port', String(model), '--api-key', this.secrets.modelKey], base)
      await waitFor(`http://127.0.0.1:${model}/health`, 'the fake model server', 30_000, this.model, join(this.tmp, 'fake-model.log'))
    }
    const brainEnv: NodeJS.ProcessEnv = {
      ...base,
      OWLETLY_BRAIN_HOST: '127.0.0.1',
      OWLETLY_BRAIN_PORT: String(brain),
      OWLETLY_BRAIN_LOG_LEVEL: 'WARNING',
      OWLETLY_BRAIN_API_KEY: this.secrets.brainKey,
      OWLETLY_BRAIN_LLM_PROVIDER: 'chain',
      OWLETLY_BRAIN_LLM_CHAIN: 'selfhosted',
      OWLETLY_BRAIN_SELFHOSTED_BASE_URL: `http://127.0.0.1:${model}/v1`,
      OWLETLY_BRAIN_SELFHOSTED_MODEL: this.llm === 'gemma' ? LOCAL_MODEL : FAKE_MODEL,
      OWLETLY_BRAIN_SELFHOSTED_API_KEY: this.secrets.modelKey,
      // a CPU model: the brain's own deadline (12 s, below owletly-core's fixed 15 s reply timeout) still bounds every
      // reply, as in production
      ...(this.llm === 'gemma' ? { OWLETLY_BRAIN_SELFHOSTED_TIMEOUT_S: '12' } : {}),
      OWLETLY_BRAIN_EMBED_PROVIDER: 'hash',
      OWLETLY_BRAIN_STT_PROVIDER: 'none',
      OWLETLY_BRAIN_TTS_PROVIDER: 'none',
    }
    if (this.llm === 'gemma') {
      // the brain's prompts into llama.cpp's prompt cache first, with all the time a cold model needs (BRAIN_WARM_UP)
      this.cfg.log('warming Gemma up with the brain’s prompts …')
      const warm = { ...brainEnv, OWLETLY_BRAIN_SELFHOSTED_TIMEOUT_S: '300' }
      await run(BRAIN_PYTHON, ['-c', BRAIN_WARM_UP], { cwd: brainDir, env: warm, timeoutMs: 400_000 }).catch((err: Error) =>
        this.cfg.log(`! warming Gemma up: ${err.message}; its first replies may fall back to the template`),
      )
    }
    this.brain = start('brain', ['-m', 'owletly_brain'], brainEnv)
    await waitFor(`http://127.0.0.1:${brain}/healthz`, 'the scratch owletly-brain', 60_000, this.brain, join(this.tmp, 'brain.log'))
    this.brainUrl = `http://127.0.0.1:${brain}`
    this.cfg.log(
      `scratch owletly-brain on ${this.brainUrl}, ${this.llm === 'gemma' ? `Gemma 4 E2B (llama.cpp) on :${model}` : `its fake model server on :${model} (no model)`}`,
    )
    return true
  }

  /**
   * OWLETLY_DEMO_LLM=gemma: Gemma 4 E2B from deploy/ai/models (or OWLETLY_MODELS_DIR) served by llama.cpp on loopback
   * `port`, with the settings of deploy/ai/compose.ai.yml (one slot, the model's own chat template, no thinking, no web
   * UI). A `llama-server` binary runs as a child process; otherwise the pinned image runs as a throwaway container, only
   * when it is already pulled (never a download). Returns false, with a warning, when neither the model file nor a
   * server is here, or it does not come up: the fake model server phrases the replies then.
   */
  private async startGemma(port: number): Promise<boolean> {
    const models = process.env.OWLETLY_MODELS_DIR || join(ROOT, 'deploy/ai/models')
    if (!existsSync(join(models, GEMMA_FILE))) {
      this.cfg.log(`! OWLETLY_DEMO_LLM=gemma: no ${GEMMA_FILE} in ${models} (deploy/ai/fetch-model.sh gemma-4-e2b-q4): the fake model server phrases the AI replies`)
      return false
    }
    const args: Record<string, string> = {
      LLAMA_ARG_ALIAS: LOCAL_MODEL,
      LLAMA_ARG_CTX_SIZE: '8192',
      LLAMA_ARG_N_PARALLEL: '1',
      LLAMA_ARG_THREADS: String(Math.max(2, Math.min(5, Number(process.env.OWLETLY_DEMO_LLM_THREADS ?? 4)))),
      LLAMA_ARG_CACHE_PROMPT: 'true',
      LLAMA_ARG_CACHE_RAM: '256',
      LLAMA_ARG_JINJA: 'true',
      LLAMA_ARG_REASONING: 'off',
      LLAMA_ARG_UI: 'false',
      LLAMA_ARG_TIMEOUT: '60',
      LLAMA_API_KEY: this.secrets.modelKey,
    }
    const log = join(this.tmp, 'gemma.log')
    const bin = llamaServerBinary()
    let proc: ChildProcess | undefined
    if (bin) {
      const fd = openSync(log, 'a')
      proc = spawn(bin, [], {
        env: { PATH: process.env.PATH, HOME: this.tmp, ...args, LLAMA_ARG_MODEL: join(models, GEMMA_FILE), LLAMA_ARG_HOST: '127.0.0.1', LLAMA_ARG_PORT: String(port) },
        stdio: ['ignore', fd, fd],
        detached: true,
      })
      closeSync(fd)
      this.model = proc
    } else {
      try {
        sh('docker', ['image', 'inspect', LLAMA_IMAGE])
      } catch {
        this.cfg.log(`! OWLETLY_DEMO_LLM=gemma: no llama-server binary and no ${LLAMA_IMAGE} image here (nothing is downloaded): the fake model server phrases the AI replies`)
        return false
      }
      const name = `owletly-demo-llm-${hex(4)}`
      // the hardening of compose.ai.yml: read-only, no capabilities, the model directory read-only, loopback only
      const run = ['run', '-d', '--rm', '--pull', 'never', '--name', name, '--user', '10002:10002', '--read-only', '--tmpfs', '/tmp:size=64m']
      run.push('--cap-drop', 'ALL', '--security-opt', 'no-new-privileges:true', '--memory', '4608m', '-p', `127.0.0.1:${port}:8080`, '-v', `${models}:/models:ro`)
      for (const [k, v] of Object.entries({ ...args, LLAMA_ARG_MODEL: `/models/${GEMMA_FILE}`, LLAMA_ARG_HOST: '0.0.0.0', LLAMA_ARG_PORT: '8080' })) run.push('-e', `${k}=${v}`)
      try {
        sh('docker', [...run, LLAMA_IMAGE])
      } catch (err) {
        this.cfg.log(`! OWLETLY_DEMO_LLM=gemma: the llama.cpp container did not start (${(err as Error).message.split('\n')[0]}): the fake model server phrases the AI replies`)
        return false
      }
      this.llmContainer = name
    }
    try {
      // loading 2.8 GB from disk takes a while on a laptop
      await waitFor(`http://127.0.0.1:${port}/health`, 'Gemma (llama.cpp)', 240_000, proc, bin ? log : undefined)
      // one short completion first: the weights are read into memory, and the server answers with this run's key
      const res = await fetch(`http://127.0.0.1:${port}/v1/chat/completions`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${this.secrets.modelKey}` },
        body: JSON.stringify({ model: LOCAL_MODEL, messages: [{ role: 'user', content: 'Say hello.' }], max_tokens: 8 }),
        signal: AbortSignal.timeout(120_000),
      })
      if (!res.ok) throw new Error(`Gemma's first completion: HTTP ${res.status} ${(await res.text()).slice(0, 200)}`)
      return true
    } catch (err) {
      this.cfg.log(`! OWLETLY_DEMO_LLM=gemma: ${(err as Error).message.split('\n')[0]}: the fake model server phrases the AI replies`)
      await this.stopGemma()
      return false
    }
  }

  private async stopGemma(): Promise<void> {
    if (this.llmContainer) {
      try {
        sh('docker', ['rm', '-f', this.llmContainer])
      } catch {
        /* already gone (it runs with --rm) */
      }
      this.llmContainer = ''
    }
    if (this.llm === 'gemma' || this.model) {
      await stopProcess(this.model, 5000)
      this.model = undefined
    }
  }

  /**
   * The scratch brain again on the fake model server instead of Gemma (whose AI chats failed): the same port and key,
   * so owletly-core goes on talking to it without a restart. Returns whether it is up.
   */
  async useFakeModel(): Promise<boolean> {
    await this.stopBrain()
    return this.startBrain('fake')
  }

  /** Stops the scratch brain and its fake model server; owletly-core started after this uses the heuristic brain. */
  async stopBrain(): Promise<void> {
    await Promise.all([stopProcess(this.brain, 5000), stopProcess(this.model, 5000)])
    this.brain = this.model = undefined
    await this.stopGemma()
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
