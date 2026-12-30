// Files on a message: pictures with a viewer, players, text and PDF previews, and plain rows for the rest.
import { API } from '@/lib/host'
import * as D from '@radix-ui/react-dialog'
import { ChevronLeft, ChevronRight, Download, ExternalLink, File, FileArchive, FileCode, FileText, X } from 'lucide-react'
import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import type { FileInfo } from '@/api/types'
import { bytes } from '@/lib/bytes'
import { Markdown } from '@/lib/markdown'
import { Button, Spinner, cx, focusBack } from '@/ui'

export const fileUrl = (f: Pick<FileInfo, 'id'>) => API + '/files/' + f.id
const TEXT = /\.(txt|log|md|csv|tsv|json|ya?ml|toml|ini|conf|cfg|env|sh|bash|go|py|js|ts|tsx|jsx|rs|java|c|h|cpp|rb|sql|xml|html|css|diff|patch|tf|hcl|rego|properties|service|dockerfile|crt|pem|csr)$/i
export const kindOf = (f: FileInfo): 'image' | 'video' | 'audio' | 'pdf' | 'text' | 'other' =>
  /^image\/(png|jpe?g|gif|webp|avif)$/.test(f.mime) ? 'image' : f.mime.startsWith('video/') ? 'video' : f.mime.startsWith('audio/') ? 'audio' : f.mime === 'application/pdf' ? 'pdf' : f.mime.startsWith('text/') || /json|yaml|toml/.test(f.mime) || TEXT.test(f.name) || /^(dockerfile|makefile)$/i.test(f.name) ? 'text' : 'other'
export function FileIcon({ f, size = 20 }: { f: FileInfo; size?: number }) { const k = kindOf(f); return /zip|tar|gzip|zst|compressed/.test(f.mime + f.name) ? <FileArchive size={size} aria-hidden /> : k === 'text' ? <FileCode size={size} aria-hidden /> : k === 'pdf' ? <FileText size={size} aria-hidden /> : <File size={size} aria-hidden /> }

const MAX_W = 400, MAX_H = 300
/** The space a picture takes, known before it loads. */
function box(f: FileInfo, many: boolean) { if (many) return { width: 168, height: 126 }; const w = f.width || MAX_W, h = f.height || MAX_H; const k = Math.min(1, MAX_W / w, MAX_H / h); return { width: Math.max(48, Math.round(w * k)), height: Math.max(36, Math.round(h * k)) } }

export function Files({ files }: { files: FileInfo[] }) {
  const [open, setOpen] = useState<number | null>(null)
  if (!files.length) return null
  const seen = files.filter((f) => ['image', 'pdf', 'text'].includes(kindOf(f))); const show = (f: FileInfo) => setOpen(seen.indexOf(f))
  const images = files.filter((f) => kindOf(f) === 'image')
  return <div className="files">
    {images.length > 0 && <div className="files-pics">{images.map((f) => { const b = box(f, images.length > 1); return <button key={f.id} type="button" className={cx('files-pic', images.length > 1 && 'crop')} style={{ aspectRatio: `${b.width} / ${b.height}`, width: b.width }} onClick={() => show(f)} aria-label={`Open ${f.name}`}><Pic f={f} /></button> })}</div>}
    {files.filter((f) => kindOf(f) !== 'image').map((f) => { const k = kindOf(f)
      if (k === 'video') return <video key={f.id} className="files-video" controls preload="metadata" src={fileUrl(f)} aria-label={f.name} style={f.width && f.height ? { aspectRatio: `${f.width} / ${f.height}` } : undefined} />
      return <div key={f.id} className="files-row"><FileIcon f={f} />
        <div className="grow">{k === 'pdf' || k === 'text' ? <button type="button" className="files-name truncate" onClick={() => show(f)}>{f.name}</button> : <a className="files-name truncate" href={fileUrl(f)} download={f.name}>{f.name}</a>}<div className="muted files-size num">{bytes(f.size)}</div>{k === 'audio' && <audio controls preload="none" src={fileUrl(f)} aria-label={f.name} />}</div>
        <a className="icon-btn" href={fileUrl(f)} download={f.name} aria-label={`Download ${f.name}`}><Download size={17} /></a></div> })}
    {open !== null && <Viewer files={seen} at={open} go={setOpen} close={() => setOpen(null)} />}
  </div>
}
function Pic({ f }: { f: FileInfo }) { const [bad, setBad] = useState(false); return bad ? <span className="files-bad">{f.name} did not load</span> : <img src={fileUrl(f) + (f.hasThumb && f.mime !== 'image/gif' ? '/thumb' : '')} alt={f.name} loading="lazy" decoding="async" draggable={false} onError={() => setBad(true)} /> }

function Viewer({ files, at, go, close }: { files: FileInfo[]; at: number; go: (n: number) => void; close: () => void }) {
  const f = files[at], k = kindOf(f), [zoom, setZoom] = useState(false); const many = files.length > 1
  useEffect(() => setZoom(false), [at])
  const step = (d: number) => go((at + d + files.length) % files.length)
  const key = (e: KeyboardEvent) => { if (!many || (e.target as HTMLElement).closest('pre')) return; if (e.key === 'ArrowRight') step(1); else if (e.key === 'ArrowLeft') step(-1) }
  return <D.Root open onOpenChange={(o) => !o && close()}><D.Portal><D.Overlay className="viewer-back" /><D.Content className="viewer" aria-describedby={undefined} onCloseAutoFocus={focusBack} onKeyDown={key}>
    <header className="viewer-head"><D.Title className="truncate grow">{f.name}</D.Title><span className="num viewer-note">{many ? `${at + 1} of ${files.length}, ` : ''}{bytes(f.size)}</span>
      <a className="icon-btn" href={fileUrl(f)} target="_blank" rel="noopener" aria-label="Open in a new tab"><ExternalLink size={18} /></a><a className="icon-btn" href={fileUrl(f)} download={f.name} aria-label="Download"><Download size={18} /></a><D.Close asChild><button className="icon-btn" aria-label="Close"><X size={20} /></button></D.Close></header>
    <div className={cx('viewer-stage', zoom && 'zoom')} onClick={(e) => e.target === e.currentTarget && close()}>
      {k === 'image' ? <button type="button" className="viewer-pic" onClick={() => setZoom(!zoom)} aria-label={zoom ? 'Fit to the window' : 'Show at full size'}><img src={fileUrl(f)} alt={f.name} /></button> : k === 'pdf' ? <iframe className="viewer-pdf" src={fileUrl(f)} title={f.name} /> : <TextFile key={f.id} f={f} />}
      {many && <><button className="viewer-step prev" onClick={() => step(-1)} aria-label="Previous file"><ChevronLeft size={26} /></button><button className="viewer-step next" onClick={() => step(1)} aria-label="Next file"><ChevronRight size={26} /></button></>}
    </div>
  </D.Content></D.Portal></D.Root>
}

const PART = 128 * 1024
function TextFile({ f }: { f: FileInfo }) {
  const [text, setText] = useState<string>(), [error, setError] = useState(''), [n, setN] = useState(0); const size = useRef(PART)
  useEffect(() => { const c = new AbortController(); setError('')
    fetch(fileUrl(f), { headers: { Range: `bytes=0-${size.current - 1}` }, signal: c.signal }).then(async (r) => { if (!r.ok) throw new Error('The file could not be read.'); setText(new TextDecoder().decode((await r.arrayBuffer()).slice(0, size.current))) }).catch((e) => e.name !== 'AbortError' && setError(e.message)); return () => c.abort() }, [f, n])
  if (error) return <div className="viewer-text empty"><p>{error}</p><Button onClick={() => setN(n + 1)}>Try again</Button></div>
  if (text === undefined) return <Spinner size={26} />
  const md = /\.md$/i.test(f.name), lang = f.name.split('.').at(-1) ?? ''; const fence = '`'.repeat(Math.max(3, ...[...text.matchAll(/`{3,}/g)].map((m) => m[0].length + 1)))
  return <div className="viewer-text scroll"><Markdown text={md ? text : `${fence}${lang}\n${text}\n${fence}`} />{f.size > size.current && <div className="viewer-more"><span className="muted">Showing the first {bytes(size.current)} of {bytes(f.size)}.</span>{size.current < 4 * 1024 * 1024 && <Button small onClick={() => { size.current *= 4; setN(n + 1) }}>Show more</Button>}</div>}</div>
}
