import type { App, AppInput } from './api'

// Every setting must be listed: the server resets the ones a form leaves out.
type FullInput = { [K in keyof Required<Omit<AppInput, 'name' | 'kind' | 'nodeId'>>]: AppInput[K] }

/** An app's configuration as it is (variables by name), to save it with one setting changed. */
export function toInput(app: App): FullInput {
  return {
    image: app.dockerfile ? '' : app.image,
    dockerfile: app.dockerfile ?? '',
    github: app.github,
    port: app.port,
    memoryMb: app.memoryMb,
    cpuReservation: app.cpuReservation,
    env: {},
    keepEnv: app.envKeys,
    volumes: app.volumes.filter((v) => !v.builtin).map((v) => v.path),
    gpu: app.gpu,
    user: app.user,
  }
}
