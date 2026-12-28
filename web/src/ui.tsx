import * as RadixDialog from '@radix-ui/react-dialog'
import * as RadixSelect from '@radix-ui/react-select'
import { Check, ChevronDown, CircleAlert, LoaderCircle, TriangleAlert, X } from 'lucide-react'
import { useEffect, useId, useRef, useState, type ButtonHTMLAttributes, type InputHTMLAttributes, type ReactNode } from 'react'
import { dismissToast, useToast } from './lib/toast'

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & { kind?: 'primary' | 'plain' | 'quiet' | 'danger'; busy?: boolean }

export function Button({ kind = 'plain', busy, children, className = '', disabled, ...rest }: ButtonProps) {
  return (
    <button type="button" className={`button ${kind} ${className}`} disabled={disabled || busy} aria-busy={busy || undefined} {...rest}>
      {busy && <LoaderCircle className="spin" size={15} aria-hidden />}
      {children}
    </button>
  )
}

export function IconButton({ label, children, className = '', ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string }) {
  return (
    <button type="button" className={`icon-button ${className}`} aria-label={label} title={label} {...rest}>
      {children}
    </button>
  )
}

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: (id: string) => ReactNode }) {
  const id = useId()
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {children(id)}
      {hint && <p className="hint">{hint}</p>}
    </div>
  )
}

type InputProps = Omit<InputHTMLAttributes<HTMLInputElement>, 'onChange'> & { label: string; hint?: ReactNode; onChange: (v: string) => void }

export function TextField({ label, hint, onChange, ...rest }: InputProps) {
  return (
    <Field label={label} hint={hint}>
      {(id) => <input id={id} className="input" autoComplete="off" spellCheck={false} onChange={(e) => onChange(e.target.value)} {...rest} />}
    </Field>
  )
}

export function Checkbox({ checked, onChange, children, label, disabled, autoFocus }: {
  checked: boolean; onChange: (v: boolean) => void; children?: ReactNode; label?: string; disabled?: boolean; autoFocus?: boolean
}) {
  return (
    <label className={`check ${children ? '' : 'bare'}`}>
      <input type="checkbox" checked={checked} disabled={disabled} autoFocus={autoFocus} aria-label={label} onChange={(e) => onChange(e.target.checked)} />
      <span className="box" aria-hidden><Check size={12} strokeWidth={3} /></span>
      {children && <span>{children}</span>}
    </label>
  )
}

export function Dot({ color }: { color?: string }) {
  return <span className="dot" data-color={color || 'slate'} aria-hidden />
}

/** The sign of a line: its first character on its colour. */
export function Badge({ name, color }: { name: string; color: string }) {
  return <span className="badge" data-color={color} aria-hidden>{[...name][0]}</span>
}

/** Several tracks becoming one. */
export function Mark() {
  return (
    <svg className="mark" viewBox="0 0 32 24" width="32" height="24" aria-hidden>
      <path data-color="sage" d="M0 3H9L16 12" /><path data-color="blue" d="M0 21H9L16 12" /><path data-color="clay" d="M0 12H16" />
      <path className="out" d="M16 12H32" /><circle cx="17" cy="12" r="4.5" />
    </svg>
  )
}

export interface Option { value: string; label: string; color?: string; separated?: boolean }

export function Select({ value, onChange, options, label, placeholder, disabled, title, id, className = '' }: {
  value: string; onChange: (v: string) => void; options: Option[]; label?: string; placeholder?: string
  disabled?: boolean; title?: string; id?: string; className?: string
}) {
  const current = options.find((o) => o.value === value)
  return (
    <RadixSelect.Root value={value} onValueChange={onChange} disabled={disabled}>
      <RadixSelect.Trigger id={id} className={`select ${className}`} aria-label={label} title={title}>
        <span className="select-value">
          {current?.color !== undefined && <Dot color={current.color} />}
          <RadixSelect.Value placeholder={placeholder}>{current?.label ?? placeholder}</RadixSelect.Value>
        </span>
        <ChevronDown size={14} aria-hidden />
      </RadixSelect.Trigger>
      <RadixSelect.Portal>
        <RadixSelect.Content className="select-menu" position="popper" sideOffset={4} collisionPadding={12}>
          <RadixSelect.Viewport>
            {options.map((o) => (
              <RadixSelect.Item key={o.value} value={o.value} className={`select-item ${o.separated ? 'separated' : ''}`}>
                {o.color !== undefined ? <Dot color={o.color} /> : <span className="dot none" aria-hidden />}
                <RadixSelect.ItemText>{o.label}</RadixSelect.ItemText>
                <RadixSelect.ItemIndicator className="select-check"><Check size={14} /></RadixSelect.ItemIndicator>
              </RadixSelect.Item>
            ))}
          </RadixSelect.Viewport>
        </RadixSelect.Content>
      </RadixSelect.Portal>
    </RadixSelect.Root>
  )
}

export function SelectField({ label, hint, ...rest }: Parameters<typeof Select>[0] & { label: string; hint?: ReactNode }) {
  return <Field label={label} hint={hint}>{(id) => <Select id={id} {...rest} />}</Field>
}

/** Errors raised while a dialog is open belong inside it: the toast would cover
 * its buttons, and is hidden from assistive technology behind a modal. */
function useDialogError(): string {
  const t = useToast()
  const before = useRef(t?.id)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!t || t.id === before.current) return
    setError(t.error ? t.text : '')
    if (t.error) dismissToast() // shown here, so it must not reappear after closing
  }, [t])
  return error
}

export function Dialog({ title, description, onClose, children, footer, wide }: {
  title: string; description?: ReactNode; onClose: () => void; children?: ReactNode; footer?: ReactNode; wide?: boolean
}) {
  const error = useDialogError()
  return (
    <RadixDialog.Root open onOpenChange={(open) => !open && onClose()}>
      <RadixDialog.Portal>
        <RadixDialog.Overlay className="overlay" />
        <RadixDialog.Content className={`dialog ${wide ? 'wide' : ''}`} {...(description ? {} : { 'aria-describedby': undefined })}>
          <header>
            <RadixDialog.Title>{title}</RadixDialog.Title>
            <RadixDialog.Close asChild><IconButton label="关闭"><X size={18} /></IconButton></RadixDialog.Close>
          </header>
          <div className="dialog-body">
            {description && <RadixDialog.Description className="muted">{description}</RadixDialog.Description>}
            {children}
          </div>
          {error && <div className="dialog-error" role="alert"><Notice kind="error">{error}</Notice></div>}
          {footer && <footer>{footer}</footer>}
        </RadixDialog.Content>
      </RadixDialog.Portal>
    </RadixDialog.Root>
  )
}

/** A panel beside the page, which stays usable. */
export function Sheet({ title, subtitle, onClose, children }: { title: string; subtitle?: ReactNode; onClose: () => void; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null)
  return (
    <RadixDialog.Root open modal={false} onOpenChange={(open) => !open && onClose()}>
      <RadixDialog.Portal>
        <RadixDialog.Content ref={box} className="sheet" aria-describedby={undefined} tabIndex={-1} onInteractOutside={(e) => e.preventDefault()}
          onEscapeKeyDown={(e) => (e.target as HTMLElement).closest?.('.condition') && e.preventDefault()} // cancels the form instead
          onOpenAutoFocus={(e) => { e.preventDefault(); box.current?.focus({ preventScroll: true }) }}>
          <header>
            <div className="grow"><RadixDialog.Title>{title}</RadixDialog.Title>{subtitle && <div className="inline muted">{subtitle}</div>}</div>
            <RadixDialog.Close asChild><IconButton label="关闭"><X size={18} /></IconButton></RadixDialog.Close>
          </header>
          {children}
        </RadixDialog.Content>
      </RadixDialog.Portal>
    </RadixDialog.Root>
  )
}

/** Options most people never need. Open when one of them is in use. */
export function More({ open = false, label = '更多选项', children }: { open?: boolean; label?: string; children: ReactNode }) {
  const [start] = useState(open)
  return <details className="more" open={start}><summary><ChevronDown size={15} aria-hidden />{label}</summary><div className="stack">{children}</div></details>
}

/** One choice of a few, all visible. */
export function Choices<T extends string>({ label, value, options, onChange, hint, hideLabel }: {
  label: string; value: T | ''; options: { value: T; label: string; color?: string }[]; onChange: (v: T) => void; hint?: ReactNode; hideLabel?: boolean
}) {
  return (
    <div className="field">
      {!hideLabel && <span className="label">{label}</span>}
      <div className="choices" role="radiogroup" aria-label={label}>
        {options.map((o) => (
          <button key={o.value} type="button" role="radio" className="choice" aria-checked={o.value === value} onClick={() => onChange(o.value)}>
            {o.color && <Dot color={o.color} />}{o.label}
          </button>
        ))}
      </div>
      {hint && <p className="hint">{hint}</p>}
    </div>
  )
}

/** A dialog with a form: Enter submits, and it closes when submitting works. */
export function FormDialog({ title, description, onClose, onSubmit, submit = '保存', disabled, children, wide, danger, extra }: {
  title: string; description?: ReactNode; onClose: () => void; onSubmit: () => Promise<boolean>; submit?: string
  disabled?: boolean; children?: ReactNode; wide?: boolean; danger?: boolean; extra?: ReactNode
}) {
  const id = useId()
  const [busy, setBusy] = useState(false)
  return (
    <Dialog title={title} description={description} onClose={onClose} wide={wide} footer={
      <>
        {extra}
        <span className="grow" />
        <Button onClick={onClose}>取消</Button>
        <Button kind={danger ? 'danger' : 'primary'} type="submit" form={id} busy={busy} disabled={disabled}>{submit}</Button>
      </>
    }>
      <form id={id} className="stack" onSubmit={async (e) => {
        e.preventDefault()
        setBusy(true)
        const ok = await onSubmit()
        setBusy(false)
        if (ok) onClose()
      }}>
        {children}
      </form>
    </Dialog>
  )
}

export function Notice({ kind = 'info', children, action }: { kind?: 'info' | 'warn' | 'error'; children: ReactNode; action?: ReactNode }) {
  const Icon = kind === 'error' ? CircleAlert : TriangleAlert
  return (
    <div className={`notice ${kind}`}>
      {kind !== 'info' && <Icon size={16} aria-label={kind === 'error' ? '错误' : '注意'} />}
      <div className="grow">{children}</div>
      {action}
    </div>
  )
}

export function Empty({ title, children, action }: { title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      <h2>{title}</h2>
      {children && <p>{children}</p>}
      {action}
      <div className="ghost" aria-hidden><i /><i /><i /><i /></div>
    </div>
  )
}

export function PageHeader({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <header className="page-header">
      <div className="grow">
        <h1>{title}</h1>
        {children && <p>{children}</p>}
      </div>
      {actions && <div className="actions">{actions}</div>}
    </header>
  )
}

/** Shows children once loaded, otherwise a placeholder or the error. */
export function Loading({ error, retry }: { error?: Error | null; retry?: () => void }) {
  if (error) return <Notice kind="error" action={retry && <Button onClick={retry}>重试</Button>}>{error.message}</Notice>
  return <div className="loading" role="status"><LoaderCircle className="spin" size={18} aria-hidden /> 正在载入</div>
}

export function Toaster() {
  const t = useToast()
  return (
    <div className="toaster" role="status" aria-live="polite">
      {t && (
        <div key={t.id} className={`toast ${t.error ? 'error' : ''}`}>
          <span className="grow">{t.text}</span>
          {t.action && <button type="button" onClick={() => { dismissToast(); t.action?.run() }}>{t.action.label}</button>}
          <IconButton label="关闭提示" onClick={dismissToast}><X size={15} /></IconButton>
        </div>
      )}
    </div>
  )
}
