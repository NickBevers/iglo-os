import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import * as jsxRuntime from 'react/jsx-runtime'
import { renderToStaticMarkup } from 'react-dom/server'
import ts from 'typescript'

test('Music fetches only on Show, copies the token and clears it on Hide', async () => {
    const source = readFileSync(new URL('./library-token.tsx', import.meta.url), 'utf8')
    const { outputText } = ts.transpileModule(source, {
        compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    })
    const state = []
    let index = 0
    function useState(initial) {
        const slot = index++
        state[slot] ??= initial
        return [state[slot], (value) => (state[slot] = value)]
    }
    const token = 'example'.repeat(8)
    let reads = 0
    let copied
    const buttons = new Map()
    const modules = {
        'react/jsx-runtime': jsxRuntime,
        react: { useState },
        sonner: { toast: { success() {}, error: assert.fail } },
        '@/components/ui/button': {
            Button({ children, onClick }) {
                buttons.set(children, onClick)
                return children
            },
        },
        '@/lib/api': {
            api: {
                async musicLibraryToken() {
                    reads++
                    return { token }
                },
            },
        },
    }
    const component = {}
    new Function('require', 'exports', 'navigator', outputText)((name) => modules[name], component, {
        clipboard: { writeText: (value) => (copied = value) },
    })
    function render() {
        index = 0
        buttons.clear()
        return renderToStaticMarkup(component.LibraryToken())
    }
    assert.ok(!render().includes(token))
    assert.equal(reads, 0)
    assert.ok(!buttons.has('Copy'))
    await buttons.get('Show')()
    assert.ok(render().includes(token))
    await buttons.get('Copy')()
    assert.equal(copied, token)
    buttons.get('Hide')()
    assert.ok(!render().includes(token))
    assert.ok(!state.includes(token))
    assert.equal(reads, 1)
})
