import { useEffect, useRef, useState } from 'react'
import { api } from '../lib/api'
import { invalidate, useResource } from '../lib/resource'
import { Icon } from './Icon'
import { useToast } from './Toast'

const ACCEPT = 'image/jpeg,image/png,image/gif,image/webp'
const MAX_BYTES = 10 * 1024 * 1024
let pendingSeq = 0

// Photos for a recipe. With a recipeId, files upload immediately to the
// recipe's file store and the cover choice is part of the form (saved with
// it). Without one (a new recipe), photos are queued in `pending` and
// uploaded by the editor right after the recipe is created.
export function PhotoManager({ recipeId, coverId, onCoverChange, pending, setPending }) {
  const toast = useToast()
  const inputRef = useRef(null)
  const [url, setUrl] = useState('')
  const [busy, setBusy] = useState(false)
  const { data: files } = useResource(recipeId ? `files:${recipeId}` : null, () => api.listRecipeFiles(recipeId))

  // Revoke preview object URLs for queued files when they go away.
  useEffect(() => () => (pending || []).forEach((p) => p.preview && URL.revokeObjectURL(p.preview)), []) // eslint-disable-line react-hooks/exhaustive-deps

  const tooBig = (file) => {
    if (file.size > MAX_BYTES) {
      toast(`${file.name} is larger than 10 MB`, { tone: 'error' })
      return true
    }
    return false
  }

  const addFiles = async (list) => {
    const chosen = [...list].filter((f) => !tooBig(f))
    if (!chosen.length) return
    if (!recipeId) {
      const items = chosen.map((file) => ({ key: `p${++pendingSeq}`, file, preview: URL.createObjectURL(file), label: file.name }))
      setPending((prev) => [...prev, ...items])
      if (!coverId) onCoverChange(items[0].key)
      return
    }
    setBusy(true)
    try {
      let first = null
      for (const file of chosen) {
        const f = await api.uploadRecipeFile(recipeId, file)
        first = first || f
      }
      invalidate(`files:${recipeId}`)
      if (!coverId && first) onCoverChange(first.id)
      toast(chosen.length === 1 ? 'Photo added' : `${chosen.length} photos added`)
    } catch (e) {
      toast(e.message, { tone: 'error' })
    } finally {
      setBusy(false)
    }
  }

  const addFromURL = async () => {
    const value = url.trim()
    if (!/^https?:\/\//i.test(value)) {
      toast('Enter an http(s) image URL', { tone: 'error' })
      return
    }
    if (!recipeId) {
      const item = { key: `p${++pendingSeq}`, url: value, preview: value, label: value }
      setPending((prev) => [...prev, item])
      if (!coverId) onCoverChange(item.key)
      setUrl('')
      return
    }
    setBusy(true)
    try {
      const f = await api.addRecipeFileFromURL(recipeId, value)
      invalidate(`files:${recipeId}`)
      if (!coverId) onCoverChange(f.id)
      setUrl('')
      toast('Photo added')
    } catch (e) {
      toast(e.message, { tone: 'error' })
    } finally {
      setBusy(false)
    }
  }

  const remove = async (item) => {
    if (!recipeId) {
      if (item.preview && item.file) URL.revokeObjectURL(item.preview)
      setPending((prev) => prev.filter((p) => p.key !== item.key))
      if (coverId === item.key) onCoverChange('')
      return
    }
    try {
      await api.deleteFile(item.id)
      if (coverId === item.id) onCoverChange('') // the server cleared it too
      invalidate(`files:${recipeId}`)
      invalidate(`recipe:${recipeId}`)
      invalidate('recipes')
      toast('Photo deleted')
    } catch (e) {
      toast(e.message, { tone: 'error' })
    }
  }

  const items = recipeId
    ? (files || []).map((f) => ({ key: f.id, id: f.id, preview: f.url, label: f.filename }))
    : pending || []

  return (
    <div className="photos">
      {items.length > 0 && (
        <ul className="photo-grid">
          {items.map((item) => {
            const isCover = coverId === item.key
            return (
              <li key={item.key} className={`photo-tile ${isCover ? 'is-cover' : ''}`}>
                <button
                  type="button"
                  className="photo-select"
                  onClick={() => onCoverChange(isCover ? '' : item.key)}
                  aria-pressed={isCover}
                  aria-label={isCover ? `${item.label}: cover photo (click to unset)` : `Make ${item.label} the cover photo`}
                  title={isCover ? 'Cover photo' : 'Make cover'}
                >
                  <img src={item.preview} alt="" loading="lazy" referrerPolicy="no-referrer" />
                  {isCover && (
                    <span className="photo-badge">
                      <Icon name="check" size={12} strokeWidth={2.5} /> Cover
                    </span>
                  )}
                </button>
                <button type="button" className="photo-remove" aria-label={`Remove ${item.label}`} onClick={() => remove(item)}>
                  <Icon name="x" size={14} />
                </button>
              </li>
            )
          })}
        </ul>
      )}

      <div className="photo-actions">
        <button type="button" className="btn btn-secondary btn-sm" onClick={() => inputRef.current && inputRef.current.click()} disabled={busy}>
          <Icon name="plus" size={16} /> {busy ? 'Adding…' : 'Upload photos'}
        </button>
        <input
          ref={inputRef}
          type="file"
          accept={ACCEPT}
          multiple
          hidden
          onChange={(e) => {
            addFiles(e.target.files)
            e.target.value = ''
          }}
        />
        <div className="photo-url">
          <input
            type="url"
            inputMode="url"
            placeholder="…or paste an image URL"
            aria-label="Image URL to add"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                addFromURL()
              }
            }}
          />
          <button type="button" className="btn btn-ghost btn-sm" onClick={addFromURL} disabled={busy || !url.trim()}>
            Add
          </button>
        </div>
      </div>
      <p className="field-hint">
        JPEG, PNG, GIF or WebP up to 10 MB. Images from URLs are downloaded and stored with the recipe.
        {recipeId ? ' Photos are saved as soon as you add them; click one to make it the cover.' : ' Click a photo to make it the cover.'}
      </p>
    </div>
  )
}
