// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { preprocess, renderMarkdown, slugify, splitDraft, toHtml } from './markdown'

const pages: Record<string, string> = { 'terms-of-service.md': '/legal/terms/', 'privacy-policy.md': '/legal/privacy/' }
const render = (md: string) => renderMarkdown(md, { pageFor: (f) => pages[f] ?? null })

describe('a legal draft file', () => {
  it('splits into the internal header and the page at the first horizontal rule; the status line says draft', () => {
    const d = splitDraft('# Title\n\n> Status: **Draft — not legal advice.** · Owner: x\n\n<!-- NOTE x -->\n\n---\n\n# Page\n\ntext\n\n---\n\n## Schedule\n')
    expect(d.header).toContain('Status: **Draft')
    expect(d.body).toMatch(/^\s*# Page\n\ntext\n\n---\n\n## Schedule\n$/) // later rules stay: they separate schedules
    expect(d.draft).toBe(true)
    expect(splitDraft('# T\n\n> Status: **Approved** 2027-01-10\n\n---\n\n# Page\n').draft).toBe(false)
    expect(splitDraft('# Page only\n').body).toBe('# Page only\n')
  })

  it('never publishes a drafting note, and publishes an alternative paragraph only when its draft says so', () => {
    const md = [
      'Before.',
      '<!-- NOTE (B-01): patiHash must not appear in public.\nSecond line. -->',
      '**[A] (publish once NEW-16 is built)** The catalog is disconnected automatically.\nStill A.',
      '**[B] (publish until NEW-16 is built)** An Owletly team member reviews it.',
      'After.',
    ].join('\n\n')
    const out = render(md).html
    expect(out).not.toMatch(/NOTE|patiHash|Second line|disconnected automatically|Still A|publish once|publish until|\[A\]|\[B\]/)
    expect(out).toContain('<p>An Owletly team member reviews it.</p>')
    expect(out).toContain('<p>Before.</p>')
    expect(out).toContain('<p>After.</p>')
    expect(preprocess('x <!-- a --> y')).toBe('x  y')
  })

  it('drops raw HTML instead of passing it through (no script can reach the page)', () => {
    const out = render('Hello <script>alert(1)</script> <img src=x onerror=alert(1)> <b style="color:red">bold</b>').html
    expect(out).not.toMatch(/<script|onerror|<img|style=|<b>/)
    expect(out).toContain('Hello')
  })

  it('takes the first level-1 heading out as the title and anchors level-2 and level-3 headings', () => {
    const r = render('# Owletly Terms of Service\n\n## 1. Who we are\n\n### 1.1 Owletly\n\n## 1. Who we are\n')
    expect(r.title).toBe('Owletly Terms of Service')
    expect(r.html).not.toContain('<h1')
    expect(r.html).toContain('<h2 id="1-who-we-are">1. Who we are</h2>')
    expect(r.html).toContain('<h3 id="1-1-owletly">1.1 Owletly</h3>')
    expect(r.html).toContain('<h2 id="1-who-we-are-2">') // unique ids
    expect(r.toc).toEqual([
      { id: '1-who-we-are', text: '1. Who we are' },
      { id: '1-who-we-are-2', text: '1. Who we are' },
    ])
    expect(slugify('Schedule A: Data terms — for “you”')).toBe('schedule-a-data-terms-for-you')
  })

  it('links another draft to its page, keeps outside and email links (https only), and unlinks internal documents', () => {
    const r = render(
      'See the [privacy policy](privacy-policy.md#5-who) and [terms](./terms-of-service.md). Internal: [ADR](../../adr/0026.md), ' +
        '[runbook](../runbooks/x.md), [unknown](acceptable-use.md). Write to privacy@owletly.com or see www.oaic.gov.au and ' +
        '[Meta](https://developers.facebook.com/terms).',
    )
    expect(r.html).toContain('<a href="/legal/privacy/#5-who">privacy policy</a>')
    expect(r.html).toContain('<a href="/legal/terms/">terms</a>')
    expect(r.html).toContain('Internal: ADR, runbook, unknown.')
    expect(r.html).toContain('<a href="mailto:privacy@owletly.com">privacy@owletly.com</a>')
    expect(r.html).toContain('<a href="https://www.oaic.gov.au">www.oaic.gov.au</a>')
    expect(r.html).toContain('<a href="https://developers.facebook.com/terms">Meta</a>')
    expect(r.html).not.toMatch(/href="http:|\.md"/)
  })

  it('marks founder facts still to fill in, but not inside code', () => {
    const r = render('**Owletly** ([TODO: Lumetrix legal name], ABN [TODO]) at `https://[TODO: API origin]/x`.')
    expect(r.html).toContain('<mark class="todo">[TODO: Lumetrix legal name]</mark>')
    expect(r.html).toContain('<mark class="todo">[TODO]</mark>')
    expect(r.html).toContain('<code>https://[TODO: API origin]/x</code>')
  })

  it('wraps tables so a wide one scrolls in its own box, and escapes text and attributes', () => {
    const r = render('| a | b |\n|---|---|\n| 1 < 2 | "q" & \'s\' |\n')
    expect(r.html).toMatch(/^<div class="table-wrap"><table>/)
    expect(r.html).toContain('<td>1 &lt; 2</td>')
    expect(r.html).toContain('<td>&quot;q&quot; &amp; &#39;s&#39;</td>')
    expect(toHtml({ type: 'element', tagName: 'a', properties: { href: 'x" onclick="y', style: 'a', onClick: 'z' }, children: [] })).toBe('<a href="x&quot; onclick=&quot;y"></a>')
  })
})
