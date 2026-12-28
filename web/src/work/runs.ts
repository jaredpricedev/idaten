// Changes to runs and their tasks, shared by the run page, the side panel and My work.
import { api } from '@/api/client'
import type { RunTask } from '@/api/types'
import { failed } from './common'

export const patchTask = (id: string, p: Partial<Pick<RunTask, 'title' | 'description' | 'assigneeId' | 'dueAt' | 'state' | 'position' | 'checklist'>>) => api.patch<RunTask>('/run-tasks/' + id, p)
export const setTaskState = (id: string, state: RunTask['state']) => patchTask(id, { state }).catch(failed)
