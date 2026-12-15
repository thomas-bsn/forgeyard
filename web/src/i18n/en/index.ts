import core from './core.ts'
import apps from './apps.ts'
import admin from './admin.ts'

/** English text for each French source text; one file per area so translators never edit the same file. */
export default { ...core, ...apps, ...admin } as Record<string, string>
