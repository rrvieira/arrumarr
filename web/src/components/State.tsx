import type { ReactNode } from 'react'

/** A page with nothing to show, or that failed to load, and why. */
export function State({ icon, title, children }: { icon: ReactNode; title: string; children?: ReactNode }) {
  return (
    <div className="state">
      {icon}
      <h2>{title}</h2>
      {children}
    </div>
  )
}
