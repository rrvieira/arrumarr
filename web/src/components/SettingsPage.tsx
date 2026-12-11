import { CircleAlert, LogIn, PlugZap, Send, Undo2 } from 'lucide-react'
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import {
  ApiError,
  checkPlexSignIn,
  fetchSettings,
  saveSettings,
  startPlexSignIn,
  testPlex,
  testService,
  testTelegram,
  type Problems,
  type Rules,
  type Service,
  type Settings,
  type SettingsState,
} from '../api'
import { SecretField, TextField } from './fields'
import { State } from './State'

/** The settings as edited: the periods stay text until saved. */
type Draft = Omit<Settings, 'rules'> & { rules: Record<keyof Rules, string> }

const toDraft = (s: Settings): Draft => ({
  ...s,
  rules: Object.fromEntries(Object.entries(s.rules).map(([k, v]) => [k, String(v)])) as Draft['rules'],
})

/** The settings of d, or the problems of the periods that aren't numbers. */
function fromDraft(d: Draft): Settings | Problems {
  const problems: Problems = {}
  const rules = {} as Rules
  for (const [k, v] of Object.entries(d.rules) as [keyof Rules, string][]) {
    if (!/^\d+$/.test(v.trim())) problems[`rules.${k}`] = 'Enter a whole number'
    rules[k] = Number(v.trim())
  }
  return Object.keys(problems).length > 0 ? problems : { ...d, rules }
}

const sameURL = (a: string, b: string) => a.trim().replace(/\/+$/, '') === b

interface Props {
  /** Called once the settings are saved. */
  onSaved: (state: SettingsState) => void
  /** Called with whether there are changes not saved yet. */
  onDirtyChange: (dirty: boolean) => void
}

/** How to reach Plex, Radarr, Sonarr and Telegram, and the periods and
 *  limits of the rules. */
export function SettingsPage({ onSaved, onDirtyChange }: Props) {
  const [saved, setSaved] = useState<SettingsState | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [problems, setProblems] = useState<Problems>({})
  const [loadError, setLoadError] = useState<string | null>(null)
  const [loads, setLoads] = useState(0)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    fetchSettings(ctrl.signal)
      .then((state) => {
        setSaved(state)
        setDraft(toDraft(state.settings))
        setProblems(state.problems)
        setLoadError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setLoadError(err.message)
      })
    return () => ctrl.abort()
  }, [loads])

  const dirty = saved !== null && draft !== null && JSON.stringify(draft) !== JSON.stringify(toDraft(saved.settings))
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange])
  useEffect(() => () => onDirtyChange(false), [onDirtyChange])
  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (ev: BeforeUnloadEvent) => ev.preventDefault()
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [dirty])

  if (!saved || !draft) {
    return loadError ? (
      <State icon={<CircleAlert size={40} />} title="Couldn't load the settings">
        <p>{loadError}</p>
        <div className="state-actions">
          <button type="button" className="btn" onClick={() => setLoads((n) => n + 1)}>
            Retry
          </button>
        </div>
      </State>
    ) : null
  }

  const forget = (...fields: string[]) =>
    setProblems((p) => {
      const rest = { ...p }
      for (const f of fields) delete rest[f]
      return rest
    })

  /** Changes a field of a section of the draft. */
  const set = <S extends keyof Draft>(section: S, change: Partial<Draft[S]>) => {
    setDraft((d) => d && { ...d, [section]: { ...d[section], ...change } })
    forget(...Object.keys(change).map((k) => `${section}.${k}`))
  }

  /** The props of the text field of a setting. */
  const field = <S extends keyof Draft>(section: S, key: keyof Draft[S] & string) => ({
    value: String(draft[section][key]),
    problem: problems[`${section}.${key}`],
    onChange: (value: string) => set(section, { [key]: value } as Partial<Draft[S]>),
  })

  /** The props of the field of a credential. */
  const secret = <S extends keyof Draft>(section: S, key: keyof Draft[S] & string) => ({
    ...field(section, key),
    saved: saved.secrets[`${section}.${key}`] ?? false,
  })

  const save = async (ev: FormEvent) => {
    ev.preventDefault()
    setSaveError(null)
    const settings = fromDraft(draft)
    if (!('plex' in settings)) {
      setProblems((p) => ({ ...p, ...settings }))
      setSaveError('Some fields are invalid.')
      return
    }
    setSaving(true)
    try {
      const state = await saveSettings(settings as Settings)
      setSaved(state)
      setDraft(toDraft(state.settings))
      setProblems(state.problems)
      onSaved(state)
    } catch (err) {
      const e = err as ApiError
      if (e.problems) {
        setProblems(e.problems)
        setSaveError(`${e.message}.`)
      } else {
        setSaveError(`Couldn't save: ${e.message}`)
      }
    } finally {
      setSaving(false)
    }
  }

  const discard = () => {
    setDraft(toDraft(saved.settings))
    setProblems(saved.problems)
    setSaveError(null)
  }

  const origin = window.location.origin
  const addProblems = (p: Problems) => setProblems((cur) => ({ ...cur, ...p }))

  return (
    <form className="settings" onSubmit={save} noValidate>
      {Object.keys(saved.problems).length > 0 && (
        <div className="notice error" role="status">
          <span>Arrumarr does nothing until the settings marked below are complete.</span>
        </div>
      )}

      <section className="settings-section" aria-labelledby="settings-plex">
        <h2 id="settings-plex">Plex</h2>
        <p className="section-hint">
          Its history tells what the household watched: only plays past Plex's watched threshold count, never items marked
          watched by hand. The household is the server owner's Plex Home, as plex.tv tells.
        </p>
        <div className="fields">
          <TextField label="Address" type="url" placeholder="http://192.168.1.10:32400" {...field('plex', 'url')} />
          <PlexSignIn onToken={(token) => set('plex', { token })} />
          <SecretField
            label="Token"
            hint={
              saved.secrets['plex.token'] && !draft.plex.token
                ? undefined
                : 'Signing in fills it in. It must be the server owner’s: a token of another account is refused.'
            }
            {...secret('plex', 'token')}
          />
          <ConnectionTest
            what={JSON.stringify(draft.plex)}
            test={async () => {
              const found = await testPlex(draft.plex)
              return `${found.name}, Plex ${found.version} · household: ${found.members.join(', ')}`
            }}
            onProblems={addProblems}
          />
        </div>
      </section>

      {(['radarr', 'sonarr'] as const).map((name) => (
        <section key={name} className="settings-section" aria-labelledby={`settings-${name}`}>
          <h2 id={`settings-${name}`}>{name === 'radarr' ? 'Radarr' : 'Sonarr'}</h2>
          <p className="section-hint">
            {name === 'radarr'
              ? 'It holds the movies, unmonitors those watched, and deletes those you choose, files and all.'
              : 'It holds the series, unmonitors the episodes watched, and deletes the files of the seasons you choose.'}{' '}
            The API key is in its Settings → General.
          </p>
          <div className="fields">
            <TextField label="Address" type="url" placeholder={name === 'radarr' ? 'http://192.168.1.10:7878' : 'http://192.168.1.10:8989'} {...field(name, 'url')} />
            <SecretField label="API key" {...secret(name, 'apiKey')} />
            <ConnectionTest
              what={JSON.stringify(draft[name])}
              test={async () => `${name === 'radarr' ? 'Radarr' : 'Sonarr'} ${(await testService(name, draft[name] as Service)).version}`}
              onProblems={addProblems}
            />
          </div>
        </section>
      ))}

      <section className="settings-section" aria-labelledby="settings-unmonitoring">
        <h2 id="settings-unmonitoring">Unmonitoring</h2>
        <p className="section-hint">
          What the household watches is unmonitored in Radarr or Sonarr, so it is neither upgraded nor downloaded again: a
          movie whole, an episode alone. Plex's history is read this often, and on “Scan now”.
        </p>
        <div className="columns">
          <NumberField label="Read Plex's history every" unit="minutes" hint="From 1 to 1440." {...field('rules', 'watchIntervalMinutes')} />
        </div>
      </section>

      <section className="settings-section" aria-labelledby="settings-rules">
        <h2 id="settings-rules">Suggestions</h2>
        <p className="section-hint">
          A movie, or a season that is over, is suggested once someone in the household watched it whole, and nobody watched
          any of it for a while.
        </p>
        <div className="columns">
          <NumberField label="Suggest after" unit="days" hint="Without plays, by anyone in the household." {...field('rules', 'idleDays')} />
          <NumberField label="Postpone for" unit="days" hint="How long a postponed suggestion stays off the list." {...field('rules', 'postponeDays')} />
          <NumberField
            label="Free space is low below"
            unit="TB"
            hint="The page shows it, and Telegram warns once. 0 for never."
            {...field('rules', 'lowSpaceTB')}
          />
        </div>
      </section>

      <section className="settings-section" aria-labelledby="settings-telegram">
        <h2 id="settings-telegram">Telegram</h2>
        <p className="section-hint">
          It tells of new suggestions, and warns when unmonitoring keeps failing. The messages come from a bot of yours:{' '}
          <a href="https://t.me/BotFather" target="_blank" rel="noreferrer">
            @BotFather
          </a>{' '}
          creates it and gives its token. Leave the token and chat empty for no messages.
        </p>
        <div className="fields">
          <SecretField label="Bot token" {...secret('telegram', 'token')} />
          <div className="columns">
            <TextField label="Chat ID" inputMode="numeric" placeholder="-1001234567890" hint="Numeric. A group's starts with -100." {...field('telegram', 'chatId')} />
            <TextField label="Topic ID" inputMode="numeric" placeholder="None" hint="For a group with topics, to have them in one." {...field('telegram', 'topicId')} />
          </div>
          <TextField
            label="Address of this page"
            type="url"
            placeholder={origin}
            hint="The messages link to it, so it must work where you read them."
            action={
              !sameURL(draft.telegram.pageUrl, origin) && (
                <button type="button" className="link-btn" onClick={() => set('telegram', { pageUrl: origin })}>
                  Use {origin}
                </button>
              )
            }
            {...field('telegram', 'pageUrl')}
          />
          <div className="columns">
            <NumberField label="Tell of suggestions at most every" unit="days" hint="And only when some are new." {...field('rules', 'notifyIntervalDays')} />
            <NumberField label="Warn when unmonitoring fails for" unit="days" hint="The warning is sent once." {...field('rules', 'warnAfterDays')} />
          </div>
          <ConnectionTest
            what={JSON.stringify(draft.telegram)}
            label="Send a test message"
            icon={<Send size={14} aria-hidden />}
            test={async () => {
              await testTelegram(draft.telegram)
              return 'Sent: check the chat.'
            }}
            onProblems={addProblems}
          />
        </div>
      </section>

      <div className="save-bar">
        <span className={`save-status${saveError ? ' failed' : ''}`} role="status">
          {saveError ?? (dirty ? 'Unsaved changes' : '')}
        </span>
        <button type="button" className="btn" disabled={!dirty || saving} onClick={discard}>
          <Undo2 size={16} aria-hidden /> Discard
        </button>
        <button type="submit" className="btn primary" disabled={!dirty || saving}>
          {saving ? 'Saving…' : 'Save'}
        </button>
      </div>
    </form>
  )
}

/** How often a sign-in in progress is checked. */
const SIGN_IN_POLL_MS = 2000

/** Signs Arrumarr in to plex.tv, as the owner lets it in a popup, for a
 *  token of its own, which plex.tv lists among the account's devices as
 *  Arrumarr, to revoke apart from the others. */
function PlexSignIn({ onToken }: { onToken: (token: string) => void }) {
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)
  // Set to stop waiting: on cancel, and once the page goes.
  const stop = useRef(false)
  useEffect(
    () => () => {
      stop.current = true
    },
    [],
  )

  const signIn = async () => {
    // Opened in the click itself, so that popup blockers let it through.
    const popup = window.open('', 'plex-sign-in', 'width=600,height=720')
    stop.current = false
    setBusy(true)
    setResult(null)
    try {
      const si = await startPlexSignIn()
      if (popup) popup.location.href = si.url
      else window.open(si.url, '_blank')
      const expires = new Date(si.expiresAt).getTime()
      let closed = false
      while (!stop.current && Date.now() < expires) {
        await new Promise((r) => setTimeout(r, SIGN_IN_POLL_MS))
        if (stop.current) break
        const r = await checkPlexSignIn(si.id)
        if (r.done && r.token) {
          popup?.close()
          onToken(r.token)
          setResult({ ok: true, text: `Signed in as ${r.account}: save to keep it.` })
          return
        }
        // The popup closed without signing in: one more look, then give up.
        if (closed) break
        closed = !!popup?.closed
      }
      popup?.close()
      setResult({ ok: false, text: stop.current || closed ? 'Not signed in.' : 'The sign-in expired: start again.' })
    } catch (err) {
      popup?.close()
      setResult({ ok: false, text: (err as ApiError).message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="connection">
      {busy ? (
        <>
          <span className="field-note">Waiting for you to sign in on plex.tv…</span>
          <button
            type="button"
            className="link-btn"
            onClick={() => {
              stop.current = true
            }}
          >
            Cancel
          </button>
        </>
      ) : (
        <button type="button" className="btn small" onClick={signIn}>
          <LogIn size={14} aria-hidden /> Sign in with Plex
        </button>
      )}
      {result && (
        <span className={result.ok ? 'connection-ok' : 'connection-failed'} role="status">
          {result.text}
        </span>
      )}
    </div>
  )
}

interface NumberFieldProps {
  label: string
  unit: 'minutes' | 'days' | 'TB'
  hint: string
  value: string
  problem?: string
  onChange: (value: string) => void
}

/** A whole number of minutes, days or TB. */
function NumberField({ label, unit, hint, value, problem, onChange }: NumberFieldProps) {
  return (
    <TextField
      label={`${label} (${unit})`}
      inputMode="numeric"
      className="short"
      hint={hint}
      value={value}
      problem={problem}
      onChange={onChange}
    />
  )
}

interface ConnectionTestProps {
  /** What is tested: a change makes the last result moot. */
  what: string
  /** Tests, and resolves with what to tell. */
  test: () => Promise<string>
  onProblems: (p: Problems) => void
  label?: string
  icon?: ReactNode
}

/** A button that tests a connection as typed, and tells how it went. */
function ConnectionTest({ what, test, onProblems, label = 'Test the connection', icon }: ConnectionTestProps) {
  const [testing, setTesting] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string; for: string } | null>(null)

  const run = async () => {
    setTesting(true)
    setResult(null)
    try {
      setResult({ ok: true, text: await test(), for: what })
    } catch (err) {
      const e = err as ApiError
      if (e.problems) onProblems(e.problems)
      setResult({ ok: false, text: e.problems ? Object.values(e.problems).join(' ') : e.message, for: what })
    } finally {
      setTesting(false)
    }
  }

  const shown = result?.for === what ? result : null
  return (
    <div className="connection">
      <button type="button" className="btn small" disabled={testing} onClick={run}>
        {icon ?? <PlugZap size={14} aria-hidden />} {testing ? 'Testing…' : label}
      </button>
      {shown && (
        <span className={shown.ok ? 'connection-ok' : 'connection-failed'} role="status">
          {shown.text}
        </span>
      )}
    </div>
  )
}
