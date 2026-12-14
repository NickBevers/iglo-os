import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'

// Base UI 1.8 gives a native <button> type="button" unless the caller sets a
// type (use-button/useButton.js, checked 2026-12-14). A form's main button
// then submits nothing. Every form with onSubmit needs a type="submit" button.
function files(dir) {
    return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
        const path = join(dir, entry.name)
        return entry.isDirectory() ? files(path) : path.endsWith('.tsx') ? [path] : []
    })
}

test('every form with onSubmit has a submit button', () => {
    const missing = files(new URL('../src', import.meta.url).pathname).filter((path) => {
        const source = readFileSync(path, 'utf8')
        return /<form\b[^>]*onSubmit=/.test(source) && !source.includes('type="submit"')
    })
    assert.deepEqual(missing, [])
})
