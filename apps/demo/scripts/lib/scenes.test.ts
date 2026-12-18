import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { describe, expect, it } from 'vitest'
import { AI_CHATS, AI_CHATS_AGAIN, SCENES, playScenes, until, type Scene, type SceneContext } from './scenes.ts'
import { BRAIN_WARM_UP, ROOT, demoLlm } from './stack.ts'

const ctx = (lines: string[]): SceneContext => ({ core: 'http://127.0.0.1:1', owner: 'o', operator: 'p', tenantId: 't', ai: false, log: (l) => lines.push(l) })

describe('playScenes', () => {
  it('plays every scene; one that fails or hangs is reported, undone and skipped', async () => {
    const lines: string[] = []
    const undone: string[] = []
    const scenes: Scene[] = [
      { name: 'first', minutes: 1, run: async () => ['one done'] },
      {
        name: 'broken',
        minutes: 1,
        run: async () => {
          throw new Error('HTTP 500')
        },
        undo: async () => void undone.push('broken'),
      },
      { name: 'stuck', minutes: 0.0005, run: (c) => sleep(60_000, [], { signal: c.signal }), undo: async () => void undone.push('stuck') },
      { name: 'last', minutes: 1, run: async () => ['last done'] },
    ]
    const r = await playScenes(ctx(lines), scenes)
    expect(r.done).toEqual(['one done', 'last done'])
    expect(r.failed).toEqual(['broken: HTTP 500', 'stuck: no end within 0.0005 min'])
    expect(undone).toEqual(['broken', 'stuck'])
    expect(lines.some((l) => l.includes('the recording goes on without it'))).toBe(true)
  })

  it('stops a scene past its time: it makes no request after that, and the undo comes last', async () => {
    const trail: string[] = []
    const looping: Scene = {
      name: 'looping',
      minutes: 0.001,
      run: async (c) => {
        // a scene waiting for an answer that never comes, as the conversations wait for the agent's reply
        await until('an answer', 60_000, async () => void trail.push('asked'), c.signal)
        return ['never']
      },
      undo: async (c) => void trail.push(c.signal ? 'undo with the scene’s signal' : 'undo'),
    }
    const r = await playScenes(ctx([]), [looping])
    expect(r.failed).toEqual(['looping: no end within 0.001 min'])
    expect(trail.at(-1)).toBe('undo')
    const asked = trail.length
    await sleep(700)
    expect(trail).toHaveLength(asked)
  })

  it('an undo that fails is reported too', async () => {
    const lines: string[] = []
    const r = await playScenes(ctx(lines), [
      {
        name: 'x',
        minutes: 1,
        run: async () => {
          throw new Error('no')
        },
        undo: async () => {
          throw new Error('still no')
        },
      },
    ])
    expect(r.failed).toEqual(['x: no'])
    expect(lines).toContain('! undoing x: still no')
  })
})

describe('SCENES', () => {
  it('each scene has a time box and a name of its own', () => {
    expect(new Set(SCENES.map((s) => s.name)).size).toBe(SCENES.length)
    for (const s of SCENES) expect(s.minutes).toBeGreaterThan(0)
    // the AI chats switch AI replies on for the shop: a failure must switch them back, the second try's too
    expect(SCENES.find((s) => s.name === AI_CHATS)?.undo).toBeTypeOf('function')
    expect(AI_CHATS_AGAIN.undo).toBeTypeOf('function')
    // the recorder tells the AI chats failed by the name the failure line starts with
    expect(AI_CHATS_AGAIN.name.startsWith(`${AI_CHATS}:`)).toBe(false)
  })
})

describe('until', () => {
  it('stops at once when the scene is stopped', async () => {
    const stop = new AbortController()
    const waiting = until('nothing', 60_000, async () => undefined, stop.signal)
    stop.abort(new Error('stopped'))
    await expect(waiting).rejects.toThrow('stopped')
  })
})

describe('the brain’s warm-up for Gemma (BRAIN_WARM_UP)', () => {
  const brain = (p: string) => readFileSync(join(ROOT, 'services/brain/src/owletly_brain', p), 'utf8')

  it('calls what the brain package still has', () => {
    expect(brain('scorecard.py')).toMatch(/async def warm_up\(provider: LLMProvider, calls: int, prompt: str = "draft"\)/)
    expect(brain('config.py')).toContain('def from_env(cls)')
    expect(brain('config.py')).toContain('llm_reply_prompt')
    expect(brain('providers/llm.py')).toMatch(/def build_llm_provider\(/)
    expect(brain('providers/chain.py')).toMatch(/def llm_scope\(/)
    for (const name of ['warm_up', 'Settings', 'llm_scope', 'build_llm_provider']) expect(BRAIN_WARM_UP).toContain(name)
  })
})

describe('demoLlm', () => {
  it('is off unless gemma is asked for', () => {
    expect(demoLlm(undefined)).toBe('fake')
    expect(demoLlm('')).toBe('fake')
    expect(demoLlm('off')).toBe('fake')
    expect(demoLlm('Gemma')).toBe('gemma')
    expect(() => demoLlm('claude')).toThrow(/OWLETLY_DEMO_LLM/)
  })
})
