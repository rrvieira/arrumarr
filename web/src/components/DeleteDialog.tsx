import { Trash2 } from 'lucide-react'
import { useEffect, useRef, type ReactNode } from 'react'

interface Props {
  title: string
  children: ReactNode
  /** The label of the button that deletes. */
  action: string
  onCancel: () => void
  onConfirm: () => void
}

/** Asks to confirm a deletion, which can't be undone. */
export function DeleteDialog({ title, children, action, onCancel, onConfirm }: Props) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    ref.current?.showModal()
  }, [])

  return (
    <dialog ref={ref} className="dialog" onClose={onCancel} aria-labelledby="delete-title">
      <h2 id="delete-title">{title}</h2>
      <p>{children}</p>
      <div className="dialog-actions">
        {/* Focused, so that Enter never deletes by mistake. */}
        <button type="button" className="btn" autoFocus onClick={() => ref.current?.close()}>
          Cancel
        </button>
        <button type="button" className="btn danger-solid" onClick={onConfirm}>
          <Trash2 size={16} aria-hidden /> {action}
        </button>
      </div>
    </dialog>
  )
}
