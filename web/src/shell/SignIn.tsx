import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { LogIn } from 'lucide-react'
import { api, Failure } from '@/api/client'
import type { ID } from '@/api/types'
import { Button, Field, Input } from '@/ui'
import { Wait } from './hooks'
import { set, signOut, start, useStore } from '@/state/store'

const Markdown = lazy(() => import('@/lib/markdown').then((m) => ({ default: m.Markdown })))
const ONCE = 'muster.auto-sign-in'
/** Codes the sign-in callback may return. Anything else gets the general sentence, so a crafted link cannot put words on this page. */
const REASONS: Record<string, string> = {
  access_denied: 'You cancelled, or your account is not allowed to use this application. Ask an administrator for access.',
  expired: 'That sign-in took too long, was already used, or was started in another browser. Start again.',
  unavailable: 'The sign-in service did not answer. Wait a minute and try again.',
}
function Mark({ name }: { name: string }) { return <div className="gate-mark"><img src="/icon.svg" alt="" width={34} height={34} /><span>{name}</span></div> }

export function SignIn() {
  const s = useStore((x) => x.settings)
  const { error, out, to } = useMemo(() => { const q = new URLSearchParams(location.search); const error = q.get('error'), out = q.has('signed-out') || !!sessionStorage.getItem('muster.signed-out'); sessionStorage.removeItem('muster.signed-out'); for (const k of ['error', 'error_description', 'signed-out']) q.delete(k); const rest = q.toString(); return { error, out, to: location.pathname + (rest ? '?' + rest : '') } }, [])
  const oidc = s?.oidc; const href = api.url('/auth/oidc/start', { to: to.startsWith('/') && !to.startsWith('//') ? to : '/' })
  const again = Date.now() - Number(sessionStorage.getItem(ONCE) ?? 0) < 15000 // came straight back: do not bounce for ever
  const auto = !!oidc?.enabled && oidc.autoRedirect && !out && !error && !again
  useEffect(() => { if (auto) { sessionStorage.setItem(ONCE, String(Date.now())); location.replace(href) } }, [auto, href])
  if (!s) return null
  if (auto) return <main className="gate"><div className="gate-in"><Mark name={s.siteName} /><p role="status">Taking you to {oidc!.name} to sign in.</p><p className="small"><a href={href}>Continue if nothing happens</a></p></div></main>
  return <main className="gate"><div className="gate-in">
    <Mark name={s.siteName} />
    <h1>{out ? 'You are signed out' : 'Sign in'}</h1>
    {error && <div className="gate-error" role="alert">{REASONS[error] ?? 'Sign-in did not finish. Try again. If it keeps failing, tell an administrator what you were doing.'}</div>}
    {oidc?.enabled && <a className="btn primary gate-btn" href={href}><LogIn size={18} aria-hidden />{out ? 'Sign in again' : 'Sign in'} with {oidc.name || 'single sign-on'}</a>}
    {s.localLogin && <Local alone={!oidc?.enabled} />}
    {!oidc?.enabled && !s.localLogin && <p className="gate-error" role="alert">No way to sign in is set up. An administrator must configure single sign-on.</p>}
  </div></main>
}

function Local({ alone }: { alone: boolean }) {
  const [open, setOpen] = useState(alone); const [u, setU] = useState(''); const [p, setP] = useState(''); const [err, setErr] = useState(''); const [busy, setBusy] = useState(false)
  if (!open) return <button className="gate-alt" onClick={() => setOpen(true)}>Use a local account</button>
  const submit = async () => { if (!u.trim() || !p) return setErr('Enter your username and password.'); setBusy(true); setErr('')
    try { await api.post('/auth/local', { username: u.trim(), password: p }); history.replaceState(null, '', location.pathname); set({ phase: 'loading' }); await start() } catch (e) { setErr((e as Failure).message); setP('') } finally { setBusy(false) } }
  return <form className="gate-form" onSubmit={(e) => { e.preventDefault(); void submit() }}>
    {!alone && <h2>Local account</h2>}
    <Field label="Username">{(a) => <Input {...a} name="username" autoComplete="username" autoCapitalize="none" autoFocus value={u} onChange={(e) => setU(e.target.value)} />}</Field>
    <Field label="Password" error={err}>{(a) => <Input {...a} name="password" type="password" autoComplete="current-password" value={p} onChange={(e) => setP(e.target.value)} />}</Field>
    <Button type="submit" kind={alone ? 'primary' : undefined} className="gate-btn" busy={busy}>Sign in</Button>
  </form>
}

export function Terms({ terms }: { terms: { id: ID; body: string } }) {
  const [busy, setBusy] = useState(false); const [err, setErr] = useState('')
  const accept = async () => { setBusy(true); setErr(''); try { await api.post('/me/terms', { id: terms.id }); await start() } catch (e) { setErr((e as Error).message) } finally { setBusy(false) } }
  return <main className="gate terms"><div className="gate-in">
    <h1>Terms of use</h1>
    <div className="terms-body scroll" tabIndex={0} role="region" aria-label="Terms of use"><Suspense fallback={<Wait />}><Markdown text={terms.body} /></Suspense></div>
    {err && <div className="gate-error" role="alert">{err}</div>}
    <div className="row"><Button kind="primary" busy={busy} onClick={accept}>I accept</Button><Button kind="quiet" onClick={() => void signOut()}>Sign out</Button></div>
  </div></main>
}
