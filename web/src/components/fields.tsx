import { useId, type ReactNode } from 'react'

interface FieldProps {
  label: string
  value: string
  onChange: (value: string) => void
  problem?: string
  hint?: ReactNode
}

interface TextFieldProps extends FieldProps {
  type?: 'text' | 'password' | 'url'
  inputMode?: 'numeric' | 'decimal' | 'url'
  placeholder?: string
  autoComplete?: string
  className?: string
  autoFocus?: boolean
  /** Shown below the field, problem or not. */
  action?: ReactNode
}

export function TextField(props: TextFieldProps) {
  const { label, value, onChange, problem, hint, type = 'text', className, action, ...input } = props
  const id = useId()
  return (
    <div className={`field${problem ? ' invalid' : ''}${className ? ` ${className}` : ''}`}>
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        type={type}
        value={value}
        onChange={(ev) => onChange(ev.target.value)}
        spellCheck={false}
        autoCapitalize="off"
        aria-invalid={problem ? true : undefined}
        aria-describedby={problem || hint ? `${id}-note` : undefined}
        {...input}
      />
      <FieldNote id={`${id}-note`} problem={problem} hint={hint} />
      {action && <p className="field-note">{action}</p>}
    </div>
  )
}

/** A credential, which the server never sends back: left empty, the saved one
 *  is kept. */
export function SecretField({ saved, hint, ...props }: FieldProps & { saved: boolean }) {
  return (
    <TextField
      type="password"
      // Keeps browsers from filling in a password of theirs.
      autoComplete="new-password"
      placeholder={saved ? '••••••••' : undefined}
      hint={hint ?? (saved ? 'Saved. Leave it empty to keep it.' : undefined)}
      {...props}
    />
  )
}

export function FieldNote({ id, problem, hint }: { id: string; problem?: string; hint?: ReactNode }) {
  if (problem) {
    return (
      <p id={id} className="field-note problem">
        {problem}
      </p>
    )
  }
  return hint ? (
    <p id={id} className="field-note">
      {hint}
    </p>
  ) : null
}
