import assert from 'node:assert/strict'
import { test } from 'node:test'

import { linkKind, musicSource } from './music-links.ts'

const list = 'PLRBp0Fe2GpgmgoscNFLxNyBVSFVdYmFkq'

test('YouTube playlists and albums are accepted like the worker takes them', () => {
    assert.equal(linkKind(`https://music.youtube.com/playlist?list=${list}`), 'YouTube playlist')
    assert.equal(linkKind(`https://www.youtube.com/playlist?list=${list}&si=abc`), 'YouTube playlist')
    assert.equal(linkKind('https://music.youtube.com/playlist?list=OLAK5uy_l1m0thk3g31NmIIz_vMIbWty'), 'YouTube album')
    assert.equal(musicSource(`https://music.youtube.com/playlist?list=${list}`).label, 'YouTube')
})

test('mixes, feeds and odd playlist links are refused', () => {
    for (const link of [
        'https://music.youtube.com/playlist?list=RDCLAK5uy_kmPRjHDECIcuVwnKsx2Ng7fyNgFKWNJFs',
        'https://music.youtube.com/playlist?list=LM',
        `https://music.youtube.com/playlist?list=${list}&list=${list}`,
        `https://youtu.be/playlist?list=${list}`,
        `https://music.youtube.com/playlist/?list=${list}`,
    ]) {
        assert.equal(linkKind(link), undefined, link)
    }
})

test('a song link keeps working', () => {
    assert.equal(linkKind(`https://music.youtube.com/watch?v=12345678901&list=${list}`), 'YouTube')
})
