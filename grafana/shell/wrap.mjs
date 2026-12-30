// Grafana loads plugins as AMD modules.
import { readFileSync, rmSync, writeFileSync } from 'node:fs'
const deps = ['react', 'react-dom', '@grafana/data', '@grafana/runtime', '@grafana/ui']
const code = readFileSync('out.js', 'utf8')
writeFileSync('module.js', `define(${JSON.stringify(['module', ...deps])}, function (module, ...libs) {\n  const names = ${JSON.stringify(deps)}\n  const require = (n) => libs[names.indexOf(n)]\n  let exports = module.exports\n${code}\n  return module.exports\n})\n`)
rmSync('out.js')
