import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react'
import { Logo, Modal } from './ui'
import { t } from './i18n'

/**
 * Lets the user frame an image before it is uploaded: drag to move it, zoom with the slider or the wheel,
 * arrows to nudge it. The image always covers the frame. Only the framed part is encoded, at outWidth ×
 * outHeight.
 */
export function ImageCropper({
  file,
  title,
  outWidth,
  outHeight,
  round,
  png,
  onCancel,
  onSave,
}: {
  file: File
  title: string
  outWidth: number
  outHeight: number
  round?: boolean
  // PNG keeps transparency, for icons; photos default to the lighter WebP or JPEG.
  png?: boolean
  onCancel: () => void
  onSave: (dataUrl: string) => Promise<void>
}) {
  const aspect = outWidth / outHeight
  const [img, setImg] = useState<HTMLImageElement | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const [frameW, setFrameW] = useState(0)
  const [zoom, setZoom] = useState(1)
  const [pos, setPos] = useState({ x: 0, y: 0 }) // image's top-left corner in the frame, in pixels
  const drag = useRef<{ x: number; y: number; px: number; py: number } | null>(null)

  useEffect(() => {
    const url = URL.createObjectURL(file)
    const i = new Image()
    i.onload = () => setImg(i)
    i.onerror = () => setError(t('Image illisible.'))
    i.src = url
    return () => URL.revokeObjectURL(url)
  }, [file])

  useEffect(() => {
    const width = box.current?.clientWidth ?? 0
    setFrameW(Math.min(width, round ? 300 : 640))
  }, [img, round])

  const frameH = frameW / aspect
  const base = img ? Math.max(frameW / img.width, frameH / img.height) : 1
  const scale = base * zoom

  function clamp(p: { x: number; y: number }, s = scale) {
    if (!img) return p
    return {
      x: Math.min(0, Math.max(frameW - img.width * s, p.x)),
      y: Math.min(0, Math.max(frameH - img.height * s, p.y)),
    }
  }

  // Start centred once the image and the frame are known.
  useEffect(() => {
    if (!img || !frameW) return
    setZoom(1)
    setPos({ x: (frameW - img.width * base) / 2, y: (frameH - img.height * base) / 2 })
  }, [img, frameW])

  function setZoomAround(next: number) {
    const z = Math.min(4, Math.max(1, next))
    // Zoom around the frame's centre, so what is in the middle stays there.
    const s = base * z
    const cx = (frameW / 2 - pos.x) / scale
    const cy = (frameH / 2 - pos.y) / scale
    setZoom(z)
    setPos(clamp({ x: frameW / 2 - cx * s, y: frameH / 2 - cy * s }, s))
  }

  function onPointerDown(e: PointerEvent<HTMLDivElement>) {
    e.currentTarget.setPointerCapture(e.pointerId)
    drag.current = { x: e.clientX, y: e.clientY, px: pos.x, py: pos.y }
  }

  function onPointerMove(e: PointerEvent<HTMLDivElement>) {
    const d = drag.current
    if (!d) return
    setPos(clamp({ x: d.px + e.clientX - d.x, y: d.py + e.clientY - d.y }))
  }

  function onKey(e: KeyboardEvent<HTMLDivElement>) {
    const step = e.shiftKey ? 40 : 10
    const moves: Record<string, [number, number]> = { ArrowLeft: [step, 0], ArrowRight: [-step, 0], ArrowUp: [0, step], ArrowDown: [0, -step] }
    const m = moves[e.key]
    if (m) {
      e.preventDefault()
      setPos(clamp({ x: pos.x + m[0], y: pos.y + m[1] }))
    } else if (e.key === '+' || e.key === '=') {
      setZoomAround(zoom + 0.1)
    } else if (e.key === '-') {
      setZoomAround(zoom - 0.1)
    }
  }

  async function save() {
    if (!img) return
    setBusy(true)
    setError('')
    try {
      const canvas = document.createElement('canvas')
      canvas.width = outWidth
      canvas.height = outHeight
      canvas.getContext('2d')!.drawImage(img, -pos.x / scale, -pos.y / scale, frameW / scale, frameH / scale, 0, 0, outWidth, outHeight)
      if (png) {
        await onSave(canvas.toDataURL('image/png'))
        return
      }
      const webp = canvas.toDataURL('image/webp', 0.85)
      // Browsers that cannot encode WebP give back a PNG: JPEG is lighter then.
      await onSave(webp.startsWith('data:image/webp') ? webp : canvas.toDataURL('image/jpeg', 0.85))
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
      setBusy(false)
    }
  }

  return (
    <Modal
      title={title}
      subtitle={t('Faites glisser l’image pour la placer, zoomez avec le curseur.')}
      onClose={onCancel}
      wide={!round}
      footer={
        <>
          <button type="button" className="btn" onClick={onCancel} disabled={busy}>
            {t('Annuler')}
          </button>
          <button type="button" className="btn btn-primary" onClick={save} disabled={busy || !img}>
            {busy ? t('Enregistrement…') : t('Enregistrer')}
          </button>
        </>
      }
    >
      <div ref={box} className="cropper-box">
        {img && frameW > 0 && (
          <div
            className={`cropper-frame ${round ? 'cropper-round' : ''}`}
            style={{ width: frameW, height: frameH }}
            tabIndex={0}
            role="application"
            aria-label={t('Zone de cadrage : flèches pour déplacer, + et - pour zoomer')}
            onPointerDown={onPointerDown}
            onPointerMove={onPointerMove}
            onPointerUp={() => (drag.current = null)}
            onPointerCancel={() => (drag.current = null)}
            onWheel={(e) => setZoomAround(zoom - e.deltaY * 0.002)}
            onKeyDown={onKey}
          >
            <img
              src={img.src}
              alt=""
              draggable={false}
              style={{ width: img.width * scale, height: img.height * scale, transform: `translate(${pos.x}px, ${pos.y}px)` }}
            />
          </div>
        )}
      </div>
      <label className="cropper-zoom">
        <span>{t('Zoom')}</span>
        <input type="range" min={1} max={4} step={0.01} value={zoom} onChange={(e) => setZoomAround(Number(e.target.value))} disabled={!img} />
      </label>
      {error && <p className="error">{error}</p>}
    </Modal>
  )
}

/**
 * Picks the instance's icon: shows the current one (or Forgeyard's), asks for an image, frames it as a
 * square and hands it over as a PNG data URL. "" means going back to Forgeyard's icon.
 */
export function IconPicker({ current, busy, onPick }: { current?: string; busy?: boolean; onPick: (dataUrl: string) => void | Promise<void> }) {
  const file = useRef<HTMLInputElement>(null)
  const [cropping, setCropping] = useState<File | null>(null)
  return (
    <div className="icon-picker">
      <Logo size={56} src={current} />
      <div className="icon-picker-text">
        <span className="muted">{current ? t('Votre icône, aussi utilisée dans l’onglet du navigateur.') : t('L’icône de Forgeyard, en attendant la vôtre.')}</span>
        <span className="row-actions">
          <button type="button" className="btn btn-small" disabled={busy} onClick={() => file.current?.click()}>
            {current ? t('Changer') : t('Choisir une icône')}
          </button>
          {current && (
            <button type="button" className="btn btn-small" disabled={busy} onClick={() => onPick('')}>
              {t('Reprendre celle de Forgeyard')}
            </button>
          )}
        </span>
      </div>
      <input
        ref={file}
        type="file"
        accept="image/png,image/jpeg,image/webp,image/gif"
        hidden
        onChange={(e) => {
          const f = e.target.files?.[0]
          e.target.value = ''
          if (f) setCropping(f)
        }}
      />
      {cropping && (
        <ImageCropper
          file={cropping}
          title={t('Cadrer l’icône')}
          outWidth={256}
          outHeight={256}
          png
          onCancel={() => setCropping(null)}
          onSave={async (dataUrl) => {
            await onPick(dataUrl)
            setCropping(null)
          }}
        />
      )}
    </div>
  )
}
