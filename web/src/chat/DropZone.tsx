import { Paperclip } from 'lucide-react'
import { useRef, useState, type DragEvent, type ReactNode } from 'react'
const has = (e: DragEvent) => [...e.dataTransfer.types].includes('Files')
export function DropZone({ name, onFiles, children }: { name: string; onFiles?: (f: File[]) => void; children: ReactNode }) {
  const [over, setOver] = useState(false), depth = useRef(0); const end = () => { depth.current = 0; setOver(false) }
  return <div className="drop" onDragEnter={(e) => { if (has(e)) { e.preventDefault(); depth.current++; if (onFiles) setOver(true) } }} onDragLeave={(e) => { if (has(e) && --depth.current <= 0) end() }} onDragOver={(e) => { if (has(e)) { e.preventDefault(); e.dataTransfer.dropEffect = onFiles ? 'copy' : 'none' } }} onDrop={(e) => { if (!has(e)) return; e.preventDefault(); end(); onFiles?.([...e.dataTransfer.files]) }}>{children}{over && <div className="drop-over" aria-hidden><Paperclip size={22} />Drop files to attach them to {name}</div>}</div>
}
