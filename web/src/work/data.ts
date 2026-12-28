// Boards and runs read across a team (or all my teams): what My work and This week are built from.
import { api, type List } from '@/api/client'
import type { Board, Card, ID, Run, RunDetail } from '@/api/types'

export const teamBoards = async (teamId: ID) => (await api.get<List<Board>>(`/teams/${teamId}/boards`)).items.filter((b) => !b.archivedAt)
export const boardWithCards = (id: ID) => api.get<{ board: Board; cards: Card[] }>('/boards/' + id)
export const teamCards = async (teamId: ID) => Promise.all((await teamBoards(teamId)).map((b) => boardWithCards(b.id)))
export const teamRuns = async (teamId: ID, status?: 'active' | 'finished') => (await api.get<List<Run>>(`/teams/${teamId}/runs`, { status })).items
export const runDetail = (id: ID) => api.get<RunDetail>('/runs/' + id)
