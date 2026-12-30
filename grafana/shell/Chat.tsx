// Idaten in a frame of its own. The frame starts blank, so nothing is loaded from another address, and neither app's styles
// reach the other. Idaten's server is this plugin's server part; live updates use the connection Grafana has open anyway.
import React, { useEffect, useRef, useState } from 'react';
import { LiveChannelConnectionState, LiveChannelScope, isLiveChannelMessageEvent, isLiveChannelStatusEvent } from '@grafana/data';
import { config, getBackendSrv, getGrafanaLiveSrv, locationService } from '@grafana/runtime';
import { useTheme2 } from '@grafana/ui';
import pluginJson from './plugin.json';

const BASE = `/a/${pluginJson.id}/chat`;
const sub = config.appSubUrl ?? '';
const API = `${sub}/api/plugins/${pluginJson.id}/resources/idaten`;
const FILES = `${sub}/public/plugins/${pluginJson.id}/idaten/`;

interface Socket {
  readyState: number;
  onmessage: ((m: { data: string }) => void) | null;
  onclose: ((e: { code: number }) => void) | null;
  send: (text: string) => void;
  close: () => void;
}

interface Host {
  api: string;
  base: string;
  start: string;
  state: unknown;
  dark: () => boolean;
  live: (since: number) => Socket;
  push: (path: string, state: unknown) => void;
  replace: (path: string, state: unknown) => void;
  back: () => void;
  onBack?: (path: string, state: unknown) => void;
  open: (path: string) => void;
  leave: () => void;
}

const random = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');

/** One Grafana Live channel that behaves like the WebSocket Idaten expects. */
export function openLive(since: number): Socket {
  const srv = getGrafanaLiveSrv();
  const path = `idaten/live/${random()}/${since}`;
  const address = { scope: LiveChannelScope.Plugin, stream: pluginJson.id, namespace: pluginJson.id, path };
  let over = false;
  const end = (code: number) => {
    if (over) {
      return;
    }
    over = true;
    socket.readyState = 3;
    channel.unsubscribe();
    socket.onclose?.({ code });
  };
  const socket: Socket = {
    readyState: 0,
    onmessage: null,
    onclose: null,
    send: (text) => void srv.publish(address, { up: JSON.parse(text) }, { useSocket: true }).catch(() => end(1006)),
    close: () => {
      // Said on the way out, so that people do not look present for another minute.
      if (!over && socket.readyState === 1) {
        srv.publish(address, { bye: true }, { useSocket: true }).catch(() => {});
      }
      end(1000);
    },
  };
  const channel = srv.getStream<{ t?: string; closed?: number }>(address).subscribe({
    next: (e) => {
      if (isLiveChannelMessageEvent(e)) {
        if (e.message.closed) {
          end(e.message.closed);
        } else if (e.message.t) {
          socket.readyState = 1;
          socket.onmessage?.({ data: JSON.stringify(e.message) });
        }
      } else if (isLiveChannelStatusEvent(e) && socket.readyState === 1 && e.state !== LiveChannelConnectionState.Connected) {
        end(1006);
      } else if (isLiveChannelStatusEvent(e) && e.error) {
        end(1006);
      }
    },
    error: () => end(1006),
    complete: () => end(1006),
  });
  return socket;
}

export default function Chat() {
  const frame = useRef<HTMLIFrameElement>(null);
  const theme = useTheme2();
  const dark = useRef(theme.isDark);
  useEffect(() => {
    dark.current = theme.isDark;
  }, [theme.isDark]);
  const [problem, setProblem] = useState('');

  useEffect(() => {
    let page = '';
    let gone = false;
    let mine = false;
    let live: Socket | undefined;
    const box = window as unknown as { __idatenHost?: Host };
    const router = locationService.getHistory();
    const inside = (at: { pathname: string; search: string; hash: string }) => at.pathname.slice(BASE.length) + at.search + at.hash || '/';
    const kept = (state: unknown) => (state as { idaten?: unknown } | undefined)?.idaten ?? null;
    const url = (path: string) => BASE + (path === '/' ? '' : path);
    const tell = (go: () => void) => {
      mine = true;
      go();
      mine = false;
    };
    const load = (start: string) => {
      const doc = frame.current?.contentDocument;
      if (gone || !doc) {
        return;
      }
      box.__idatenHost = {
        api: API,
        base: sub + BASE,
        start,
        state: kept(router.location.state),
        dark: () => dark.current,
        live: (since) => (live = openLive(since)),
        push: (path, state) => tell(() => router.push(url(path), { idaten: state })),
        replace: (path, state) => tell(() => router.replace(url(path), { idaten: state })),
        back: () => router.goBack(),
        open: load,
        leave: () => window.location.assign(sub + '/logout'),
      };
      doc.open();
      doc.write(page);
      doc.close();
    };
    (async () => {
      try {
        await getBackendSrv().get(`/api/plugins/${pluginJson.id}/resources/idaten/api/v1/me`, undefined, undefined, { showErrorAlert: false });
        const html = await (await fetch(FILES + 'index.html')).text();
        page = html.replace(/(src|href)="\.\//g, `$1="${FILES}`).replace(/<link rel="manifest"[^>]*>/, '');
        load(inside(router.location));
      } catch (e) {
        const message = (e as { data?: { error?: { message?: string } } }).data?.error?.message;
        setProblem(message ?? 'Chat did not answer. Try again in a moment.');
      }
    })();
    const unlisten = router.listen((at: typeof router.location) => {
      if (!mine && (at.pathname === BASE || at.pathname.startsWith(`${BASE}/`))) {
        box.__idatenHost?.onBack?.(inside(at), kept(at.state));
      }
    });
    const bye = () => live?.close();
    window.addEventListener('pagehide', bye);
    return () => {
      gone = true;
      bye();
      window.removeEventListener('pagehide', bye);
      unlisten();
      delete box.__idatenHost;
    };
  }, []);

  if (problem) {
    return <p role="alert">{problem}</p>;
  }
  return (
    <iframe
      ref={frame}
      title="Chat"
      allow="microphone; camera; display-capture; clipboard-write"
      style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', border: 0 }}
    />
  );
}
