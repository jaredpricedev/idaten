// Fixed ids of the made-up team, for the walkthroughs and the examples.
import type { ID } from '@/api/types'
import { MADE_UP } from './on'

export const id = (n: number): ID => MADE_UP + String(n).padStart(12, '0')
export const TEAM = id(1)
export const PEOPLE = { maya: id(11), theo: id(12), ines: id(13), kofi: id(14), alerts: id(15) }
export const CHANNELS = { general: id(21), help: id(22), upgrades: id(23), incidents: id(24), alerts: id(25), network: id(26), random: id(27), theo: id(28) }
export const SAID = { plan: id(1001), runners: id(1002), answer: id(1004), vpn: id(1005), cert: id(1006), stay: id(1007), alert: id(1008), dm: id(1009), dev: id(1010), downtime: id(1011) }
export const WORK = { upgrade: id(41), playbook: id(42), incident: id(43), run: id(44), board: id(46), page: id(48) }
export const KEY = 'DEMO'

