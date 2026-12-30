// Builds the interface for the frame inside a Grafana app plugin: addresses are relative to where the files lie.
import base from './vite.config'
import { defineConfig, mergeConfig } from 'vite'
export default mergeConfig(base, defineConfig({ base: './', build: { outDir: 'dist-grafana', emptyOutDir: true } }))
