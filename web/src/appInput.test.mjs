import assert from 'node:assert/strict'
import test from 'node:test'
import { toInput } from './appInput.ts'

test('saving one setting of an app keeps all the others', () => {
  const settings = {
    image: 'nginx',
    github: { installationId: 1, repoId: 2, branch: 'main' },
    port: 80,
    memoryMb: 512,
    cpuReservation: 0.5,
    gpu: { vendor: 'nvidia', all: true },
    user: '1000:1000',
  }
  const app = { ...settings, id: 3, envKeys: ['TOKEN'], volumes: [{ path: '/root', sizeBytes: 1, builtin: true }, { path: '/data', sizeBytes: 1 }] }
  assert.deepEqual(toInput(app), { ...settings, dockerfile: '', env: {}, keepEnv: ['TOKEN'], volumes: ['/data'] })
  assert.deepEqual([toInput({ ...app, dockerfile: 'FROM x' }).image, toInput({ ...app, dockerfile: 'FROM x' }).dockerfile], ['', 'FROM x'])
})
