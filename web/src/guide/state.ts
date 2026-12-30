// Show me around: whether it is on, and which screens it has been to. The rest is loaded when it is first used.
import { create } from 'zustand'
export const useGuide = create<{ on: boolean; seen: ReadonlySet<string> }>(() => ({ on: false, seen: new Set() }))
export const showAround = () => useGuide.setState({ on: true })
export const endGuide = () => useGuide.setState({ on: false })
