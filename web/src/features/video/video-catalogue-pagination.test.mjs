import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import * as jsxRuntime from 'react/jsx-runtime'
import { renderToStaticMarkup } from 'react-dom/server'
import ts from 'typescript'

const source = readFileSync(new URL('./video-catalogue-pagination.tsx', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

class ApiError extends Error {
    constructor(code) {
        super(code)
        this.code = code
    }
}

test('expired catalogue cursors reset only the current list and show no error', async () => {
    const queryKey = ['video', 'catalogue', 'search', 'viewer', { q: 'a film' }]
    const expired = new ApiError('cursor_expired')
    let cacheError = expired
    let effect
    const resets = []
    const modules = {
        react: {
            useEffect(callback) {
                effect = callback
            },
        },
        'react/jsx-runtime': jsxRuntime,
        '@tanstack/react-query': {
            useQueryClient: () => ({
                getQueryState: () => ({ error: cacheError }),
                async resetQueries(filters) {
                    resets.push(filters)
                    cacheError = null
                },
            }),
        },
        '@/components/ui/button': { Button: 'button' },
        '@/lib/api': { ApiError },
        './video-error': { VideoError: () => jsxRuntime.jsx('p', { children: 'Error' }) },
    }
    const exports = {}
    new Function('require', 'exports', outputText)((name) => modules[name], exports)
    const render = (error) =>
        renderToStaticMarkup(
            exports.VideoCataloguePagination({
                query: { error, hasNextPage: true, isFetching: false, isFetchingNextPage: false },
                options: { queryKey },
            }),
        )

    assert.equal(render(expired), '')
    effect()
    effect()
    assert.deepEqual(resets, [{ queryKey, exact: true }])

    const unrelated = new ApiError('service_down')
    cacheError = unrelated
    assert.match(render(unrelated), /Error/)
    effect()
    assert.equal(resets.length, 1)
    assert.match(render(null), /Load more/)
})
