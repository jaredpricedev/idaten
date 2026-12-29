import { build } from 'esbuild'

// Mattermost already has these on window. A second copy of React would break its hooks.
const globals = { react: 'React', 'react-dom': 'ReactDOM', 'react-redux': 'ReactRedux', redux: 'Redux' }
const external = {
  name: 'globals',
  setup(b) {
    b.onResolve({ filter: /^(react|react-dom|react-redux|redux)$/ }, (a) => ({ path: a.path, namespace: 'global' }))
    b.onLoad({ filter: /.*/, namespace: 'global' }, (a) => ({ contents: `module.exports = window.${globals[a.path]}` }))
  },
}

await build({ entryPoints: ['src/index.tsx'], outfile: 'dist/main.js', bundle: true, format: 'iife', minify: true, target: 'es2021', loader: { '.css': 'text' }, plugins: [external], logLevel: 'info' })
