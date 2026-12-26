import { afterEach, describe, expect, it } from 'vitest'
import { resolveFocusTarget } from './focus-target.js'

function mount(html: string): HTMLElement {
  const root = document.createElement('div')
  root.innerHTML = html
  document.body.append(root)
  return root
}

afterEach(() => {
  document.body.replaceChildren()
})

describe('resolveFocusTarget', () => {
  it('returns the root itself when it is focusable', () => {
    const root = mount('<input id="inner">')
    const input = root.querySelector('input') as HTMLInputElement
    expect(resolveFocusTarget(input)).toBe(input)
  })

  it('returns the root itself when it carries a non-negative tabindex', () => {
    const root = mount('<input id="inner">')
    root.setAttribute('tabindex', '0')
    expect(resolveFocusTarget(root)).toBe(root)
  })

  it('returns null when nothing in the root is focusable', () => {
    const root = mount('<span>text</span><div></div>')
    expect(resolveFocusTarget(root)).toBeNull()
  })

  it('returns the first focusable descendant in document order', () => {
    const root = mount('<span></span><a href="#x" id="link"></a><button id="b"></button>')
    expect(resolveFocusTarget(root)?.id).toBe('link')
  })

  it('accepts a button, a select, a textarea and a tabindex=0 element', () => {
    for (const markup of [
      '<button id="t"></button>',
      '<select id="t"></select>',
      '<textarea id="t"></textarea>',
      '<div id="t" tabindex="0"></div>',
    ]) {
      expect(resolveFocusTarget(mount(markup))?.id).toBe('t')
    }
  })

  it('skips a disabled input', () => {
    const root = mount('<input id="skip" disabled><input id="pick">')
    expect(resolveFocusTarget(root)?.id).toBe('pick')
  })

  it('skips a hidden input', () => {
    const root = mount('<input id="skip" type="hidden"><input id="pick">')
    expect(resolveFocusTarget(root)?.id).toBe('pick')
  })

  it('skips an aria-hidden element even with tabindex=0', () => {
    const root = mount('<div id="skip" tabindex="0" aria-hidden="true"></div><input id="pick">')
    expect(resolveFocusTarget(root)?.id).toBe('pick')
  })

  it('skips an element with tabindex=-1, native control or not', () => {
    const root = mount(
      '<input id="skip1" tabindex="-1"><div id="skip2" tabindex="-1"></div><input id="pick">',
    )
    expect(resolveFocusTarget(root)?.id).toBe('pick')
  })

  it('skips an anchor without href', () => {
    const root = mount('<a id="skip">no href</a><input id="pick">')
    expect(resolveFocusTarget(root)?.id).toBe('pick')
  })

  it('looks the target up at call time', () => {
    const root = mount('<input id="first">')
    expect(resolveFocusTarget(root)?.id).toBe('first')
    root.innerHTML = '<textarea id="second"></textarea>'
    expect(resolveFocusTarget(root)?.id).toBe('second')
  })
})
