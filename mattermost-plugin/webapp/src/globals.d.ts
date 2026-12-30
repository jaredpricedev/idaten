declare module '*.css' { const text: string; export default text }
declare module 'react-redux' { export function useSelector<T>(select: (state: any) => T): T }
interface Window {
  basename?: string
  registerPlugin(id: string, plugin: object): void
  WebappUtils?: { browserHistory: { push(path: string): void } }
}
