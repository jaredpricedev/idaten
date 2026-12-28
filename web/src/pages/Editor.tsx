import { useEffect, useRef, type RefObject } from 'react'
import { Compartment, EditorState } from '@codemirror/state'
import { drawSelection, EditorView, keymap, placeholder } from '@codemirror/view'
import { defaultKeymap } from '@codemirror/commands'
import { markdown, markdownLanguage } from '@codemirror/lang-markdown'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { tags as t } from '@lezer/highlight'
import { yCollab, yUndoManagerKeymap } from 'y-codemirror.next'
import type { PageSync } from './sync'

const colours = HighlightStyle.define([
  { tag: t.heading1, fontSize: 'var(--t-xl)', fontWeight: '700' },
  { tag: t.heading2, fontSize: 'var(--t-lg)', fontWeight: '700' },
  { tag: t.heading, fontWeight: '700' },
  { tag: t.strong, fontWeight: '700' },
  { tag: t.emphasis, fontStyle: 'italic' },
  { tag: t.strikethrough, textDecoration: 'line-through' },
  { tag: [t.link, t.url], color: 'var(--link)' },
  { tag: [t.monospace], fontFamily: 'var(--mono)', fontSize: '.93em' },
  { tag: [t.processingInstruction, t.meta, t.contentSeparator, t.quote, t.comment], color: 'var(--ink-3)' },
])

export interface EditorHandle { reveal: (line: number) => void }

export function Editor({ sync, canEdit, handle }: { sync: PageSync; canEdit: boolean; handle: RefObject<EditorHandle | null> }) {
  const host = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView | null>(null)
  const editable = useRef(new Compartment())
  const mode = (on: boolean) => [EditorView.editable.of(on), EditorState.readOnly.of(!on)]

  useEffect(() => {
    const v = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: sync.text.toString(),
        extensions: [
          keymap.of([...yUndoManagerKeymap, ...defaultKeymap]),
          drawSelection(),
          EditorView.lineWrapping,
          markdown({ base: markdownLanguage }),
          syntaxHighlighting(colours),
          placeholder('Write in Markdown. Everyone on this page sees changes as they happen.'),
          EditorView.contentAttributes.of({ 'aria-label': 'Page text, Markdown', spellcheck: 'true' }),
          EditorView.domEventHandlers({ blur: () => { sync.flushNow() } }),
          yCollab(sync.text, sync.awareness, { undoManager: sync.undo }),
          editable.current.of(mode(canEdit)),
        ],
      }),
    })
    view.current = v
    handle.current = {
      reveal: (line) => {
        const pos = v.state.doc.line(Math.min(line + 1, v.state.doc.lines)).from
        v.dispatch({ selection: { anchor: pos }, effects: EditorView.scrollIntoView(pos, { y: 'start', yMargin: 12 }) })
        v.focus()
      },
    }
    return () => { handle.current = null; view.current = null; v.destroy() }
  }, [sync])
  useEffect(() => { view.current?.dispatch({ effects: editable.current.reconfigure(mode(canEdit)) }) }, [canEdit])

  return <div className="pg-editor" ref={host} />
}
