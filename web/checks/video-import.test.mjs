import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { Children } from 'react'
import * as jsxRuntime from 'react/jsx-runtime'
import ts from 'typescript'

const source = readFileSync(new URL('../src/features/video/video-import.tsx', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

function findSelects(node) {
    if (node?.type === 'Select') return [node.props]
    return Children.toArray(node?.props?.children).flatMap(findSelects)
}

test('Video import keeps the preview when reselecting the current user or viewer', () => {
    const user = { id: 'user-id', name: 'Jellyfin user' }
    const viewer = { id: 'viewer-id', label: 'Video viewer' }
    const review = { preview: { matched: [] }, request: { import_id: 'preview-id' } }
    const state = [true, '', '', review]
    const writes = []
    let hookIndex = 0
    let resets = 0
    const modules = {
        react: {
            useId: () => 'import',
            useState: () => {
                const index = hookIndex++
                return [
                    state[index],
                    (value) => {
                        writes.push([index, value])
                        state[index] = value
                    },
                ]
            },
        },
        'react/jsx-runtime': jsxRuntime,
        '@tanstack/react-query': {
            useQueryClient: () => ({}),
            useQuery: () => ({ data: { items: [user] } }),
            useMutation: () => ({
                reset() {
                    resets++
                },
            }),
        },
        '@/lib/video': { videoKey: [], videoApi: {} },
    }
    const exports = {}
    new Function('require', 'exports', outputText)((name) => {
        if (modules[name]) return modules[name]
        // The JSX tree is inspected before child components render.
        return new Proxy({}, { get: (_, component) => component })
    }, exports)

    const [userSelect, viewerSelect] = findSelects(exports.VideoImport({ viewers: [viewer] }))
    assert.equal(userSelect.value, user.id)
    assert.equal(viewerSelect.value, viewer.id)
    userSelect.onValueChange(user.id)
    viewerSelect.onValueChange(viewer.id)
    assert.deepEqual(writes, [])
    assert.equal(state[3], review)
    assert.equal(resets, 0)

    for (const [select, index] of [
        [userSelect, 1],
        [viewerSelect, 2],
    ]) {
        state[3] = review
        writes.length = 0
        resets = 0
        select.onValueChange('')
        assert.deepEqual(writes, [
            [index, ''],
            [3, undefined],
        ])
        assert.equal(resets, 2)
    }
})
