import {
  Activity,
  AlertTriangle,
  ArrowUpRight,
  BookOpen,
  Check,
  CheckCircle2,
  ChevronDown,
  CircleAlert,
  Clock3,
  ExternalLink,
  FileSearch,
  GitBranch,
  LayoutDashboard,
  LoaderCircle,
  LockKeyhole,
  LogOut,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  ShieldCheck,
  Sparkles,
  TerminalSquare,
  X,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import type { FormEvent } from 'react'
import { apiRequest, jsonBody } from './api'
import type {
  AgentRun,
  AgentRunDetail,
  Evidence,
  Incident,
  IncidentIntelligence,
  Organization,
  Project,
  ProjectDashboard,
  RemediationPlan,
  Service,
  TimelineEvent,
} from './types'
import './App.css'

type DetailTab = 'overview' | 'investigation' | 'evidence' | 'timeline' | 'remediation'
type MainView = 'overview' | 'incidents'

interface IncidentDetails {
  timeline: TimelineEvent[]
  evidence: Evidence[]
  intelligence: IncidentIntelligence | null
  runs: AgentRun[]
  plans: RemediationPlan[]
  errors: string[]
}

const emptyDetails: IncidentDetails = {
  timeline: [],
  evidence: [],
  intelligence: null,
  runs: [],
  plans: [],
  errors: [],
}

const terminalRunStatuses = new Set(['completed', 'failed', 'timed_out', 'cancelled'])

function formatDate(value: string | undefined, options?: Intl.DateTimeFormatOptions): string {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  return new Intl.DateTimeFormat(undefined, options ?? {
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  }).format(date)
}

function elapsed(value: string): string {
  const time = new Date(value).getTime()
  if (Number.isNaN(time)) return 'Unknown time'
  const minutes = Math.max(0, Math.floor((Date.now() - time) / 60_000))
  if (minutes < 1) return 'Just now'
  if (minutes < 60) return `${minutes}m ago`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}h ago`
  return `${Math.floor(hours / 24)}d ago`
}

function pretty(value: unknown): string {
  if (value === undefined || value === null) return 'No additional details.'
  if (typeof value === 'string') return value
  return JSON.stringify(value, null, 2)
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : 'Something went wrong. Please try again.'
}

function hasContent(value: unknown): boolean {
  if (value === null || value === undefined) return false
  if (typeof value === 'string') return value.length > 0
  if (Array.isArray(value)) return value.length > 0
  if (typeof value === 'object') return Object.keys(value).length > 0
  return true
}

function safeExternalUrl(value: string): string | null {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : null
  } catch {
    return null
  }
}

function StatCard({
  label,
  value,
  detail,
  icon: Icon,
  tone,
}: {
  label: string
  value: number
  detail: string
  icon: LucideIcon
  tone: 'red' | 'amber' | 'green' | 'blue'
}) {
  return (
    <article className="stat-card">
      <div className={`stat-icon ${tone}`}><Icon size={18} /></div>
      <div className="stat-content">
        <span className="stat-label">{label}</span>
        <strong>{value.toLocaleString()}</strong>
        <span className="stat-detail">{detail}</span>
      </div>
    </article>
  )
}

function SeverityBadge({ severity }: { severity: string }) {
  return <span className={`severity-badge ${severity}`}>{severity}</span>
}

function StatusBadge({ status }: { status: string }) {
  return <span className={`status-badge ${status}`}>{status.replaceAll('_', ' ')}</span>
}

function JsonPanel({ value }: { value: unknown }) {
  return <pre className="json-panel">{pretty(value)}</pre>
}

function App() {
  const [loadingOrganizations, setLoadingOrganizations] = useState(
    () => Boolean(sessionStorage.getItem('project-one-token')),
  )
  const [loadingProjects, setLoadingProjects] = useState(
    () => Boolean(sessionStorage.getItem('project-one-token')),
  )
  const [loadingDashboard, setLoadingDashboard] = useState(
    () => Boolean(sessionStorage.getItem('project-one-token')),
  )
  const [token, setToken] = useState(() => sessionStorage.getItem('project-one-token') ?? '')
  const [tokenDraft, setTokenDraft] = useState('')
  const [organizations, setOrganizations] = useState<Organization[]>([])
  const [projects, setProjects] = useState<Project[]>([])
  const [services, setServices] = useState<Service[]>([])
  const [organizationId, setOrganizationId] = useState('')
  const [projectId, setProjectId] = useState('')
  const [dashboard, setDashboard] = useState<ProjectDashboard | null>(null)
  const [incidents, setIncidents] = useState<Incident[]>([])
  const [mainView, setMainView] = useState<MainView>('overview')
  const [selectedIncident, setSelectedIncident] = useState<Incident | null>(null)
  const [details, setDetails] = useState<IncidentDetails>(emptyDetails)
  const [detailsLoading, setDetailsLoading] = useState(false)
  const [detailTab, setDetailTab] = useState<DetailTab>('overview')
  const [runDetails, setRunDetails] = useState<Record<string, AgentRunDetail>>({})
  const [searchText, setSearchText] = useState('')
  const [statusFilter, setStatusFilter] = useState('all')
  const [severityFilter, setSeverityFilter] = useState('all')
  const [refreshTick, setRefreshTick] = useState(0)
  const [lastUpdated, setLastUpdated] = useState('')
  const [pageError, setPageError] = useState('')
  const [notice, setNotice] = useState('')
  const [runningInvestigation, setRunningInvestigation] = useState(false)
  const [savingIncident, setSavingIncident] = useState(false)
  const [savingPlan, setSavingPlan] = useState(false)
  const [showNewIncident, setShowNewIncident] = useState(false)
  const [newIncidentTitle, setNewIncidentTitle] = useState('')
  const [newIncidentSummary, setNewIncidentSummary] = useState('')
  const [newIncidentSeverity, setNewIncidentSeverity] = useState('medium')
  const [planTitle, setPlanTitle] = useState('Investigate service recovery')
  const [planActionType, setPlanActionType] = useState('restart_service')
  const [planTarget, setPlanTarget] = useState('')

  const selectedProject = projects.find((project) => project.id === projectId)
  const selectedOrganization = organizations.find((organization) => organization.id === organizationId)
  const serviceNames = useMemo(
    () => new Map(services.map((service) => [service.id, service.name])),
    [services],
  )

  useEffect(() => {
    if (!notice) return
    const timer = window.setTimeout(() => setNotice(''), 4200)
    return () => window.clearTimeout(timer)
  }, [notice])

  useEffect(() => {
    if (!selectedIncident) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setSelectedIncident(null)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [selectedIncident])

  useEffect(() => {
    if (!token) return
    let active = true
    apiRequest<Organization[]>(token, '/organizations')
      .then((items) => {
        if (!active) return
        setOrganizations(items)
        setPageError('')
        const savedOrganization = sessionStorage.getItem('project-one-organization')
        const saved = items.find((item) => item.id === savedOrganization)
        const sample = items.find((item) => item.slug === 'sample-store')
        const initial = saved ?? sample ?? items[0]
        setOrganizationId(initial?.id ?? '')
        if (!items.length) {
          setPageError('This account has no organizations yet. Create one through the API, then reconnect.')
          setLoadingProjects(false)
          setLoadingDashboard(false)
        }
      })
      .catch((error: unknown) => {
        if (active) {
          setPageError(errorText(error))
          setLoadingProjects(false)
          setLoadingDashboard(false)
        }
      })
      .finally(() => {
        if (active) setLoadingOrganizations(false)
      })
    return () => { active = false }
  }, [token])

  useEffect(() => {
    if (!token || !organizationId) return
    let active = true
    apiRequest<Project[]>(token, `/organizations/${encodeURIComponent(organizationId)}/projects`)
      .then((items) => {
        if (!active) return
        setProjects(items)
        const savedOrganization = sessionStorage.getItem('project-one-organization')
        const savedProjectId = savedOrganization === organizationId
          ? sessionStorage.getItem('project-one-project')
          : null
        const saved = items.find((item) => item.id === savedProjectId)
        const sample = items.find((item) => item.slug === 'sample-store-demo')
        if (!items.length) {
          setPageError('This workspace has no projects yet.')
          setLoadingDashboard(false)
        }
        setProjectId((current) => {
          const currentProject = items.find((item) => item.id === current)
          return saved?.id ?? currentProject?.id ?? sample?.id ?? items[0]?.id ?? ''
        })
      })
      .catch((error: unknown) => {
        if (active) {
          setPageError(errorText(error))
          setLoadingDashboard(false)
        }
      })
      .finally(() => {
        if (active) setLoadingProjects(false)
      })
    return () => { active = false }
  }, [token, organizationId])

  useEffect(() => {
    if (!token || !projectId) return
    let active = true
    const loadProject = async () => {
      try {
        const [nextDashboard, nextIncidents, nextServices] = await Promise.all([
          apiRequest<ProjectDashboard>(token, `/projects/${encodeURIComponent(projectId)}/dashboard`),
          apiRequest<Incident[]>(token, `/projects/${encodeURIComponent(projectId)}/incidents?limit=100`),
          apiRequest<Service[]>(token, `/projects/${encodeURIComponent(projectId)}/services`),
        ])
        if (!active) return
        setDashboard(nextDashboard)
        setIncidents(nextIncidents)
        setServices(nextServices)
        setPageError('')
        setLastUpdated(new Date().toISOString())
      } catch (error) {
        if (active) setPageError(errorText(error))
      } finally {
        if (active) setLoadingDashboard(false)
      }
    }
    void loadProject()
    const timer = window.setInterval(() => void loadProject(), 30_000)
    return () => {
      active = false
      window.clearInterval(timer)
    }
  }, [token, projectId, refreshTick])

  useEffect(() => {
    const incidentId = selectedIncident?.id
    if (!token || !incidentId) return
    let active = true
    const encodedIncidentId = encodeURIComponent(incidentId)
    const requests = [
      apiRequest<TimelineEvent[]>(token, `/incidents/${encodedIncidentId}/timeline`),
      apiRequest<Evidence[]>(token, `/incidents/${encodedIncidentId}/evidence`),
      apiRequest<IncidentIntelligence>(token, `/incidents/${encodedIncidentId}/intelligence`),
      apiRequest<AgentRun[]>(token, `/incidents/${encodedIncidentId}/agent-runs`),
      apiRequest<RemediationPlan[]>(token, `/incidents/${encodedIncidentId}/remediation-plans`),
    ] as const
    Promise.allSettled(requests)
      .then((results) => {
        if (!active) return
        const next: IncidentDetails = { ...emptyDetails, errors: [] }
        const labels = ['Timeline', 'Evidence', 'Intelligence', 'Agent runs', 'Remediation plans']
        results.forEach((result, index) => {
          if (result.status === 'rejected') {
            next.errors.push(`${labels[index]}: ${errorText(result.reason)}`)
            return
          }
          switch (index) {
            case 0: next.timeline = result.value as TimelineEvent[]; break
            case 1: next.evidence = result.value as Evidence[]; break
            case 2: next.intelligence = result.value as IncidentIntelligence; break
            case 3: next.runs = result.value as AgentRun[]; break
            case 4: next.plans = result.value as RemediationPlan[]; break
          }
        })
        setDetails(next)
      })
      .finally(() => {
        if (active) setDetailsLoading(false)
      })
    return () => { active = false }
  }, [token, selectedIncident?.id, refreshTick])

  const refresh = useCallback(() => {
    setLoadingDashboard(true)
    setRefreshTick((value) => value + 1)
  }, [])

  const connect = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const nextToken = tokenDraft.trim()
    if (!nextToken) return
    sessionStorage.setItem('project-one-token', nextToken)
    sessionStorage.removeItem('project-one-organization')
    sessionStorage.removeItem('project-one-project')
    setOrganizations([])
    setProjects([])
    setProjectId('')
    setOrganizationId('')
    setPageError('')
    setLoadingOrganizations(true)
    setLoadingProjects(true)
    setLoadingDashboard(true)
    setToken(nextToken)
    setTokenDraft('')
  }

  const disconnect = () => {
    sessionStorage.removeItem('project-one-token')
    sessionStorage.removeItem('project-one-organization')
    sessionStorage.removeItem('project-one-project')
    setToken('')
    setOrganizations([])
    setProjects([])
    setDashboard(null)
    setIncidents([])
    setSelectedIncident(null)
    setDetails(emptyDetails)
    setPageError('')
  }

  const changeOrganization = (value: string) => {
    sessionStorage.setItem('project-one-organization', value)
    sessionStorage.removeItem('project-one-project')
    setOrganizationId(value)
    setProjectId('')
    setProjects([])
    setDashboard(null)
    setIncidents([])
    setLoadingProjects(true)
    setLoadingDashboard(true)
  }

  const changeProject = (value: string) => {
    sessionStorage.setItem('project-one-organization', organizationId)
    sessionStorage.setItem('project-one-project', value)
    setProjectId(value)
    setLoadingDashboard(true)
  }

  const filteredIncidents = useMemo(() => {
    const query = searchText.trim().toLowerCase()
    return incidents.filter((incident) => {
      const matchesStatus = statusFilter === 'all' || incident.status === statusFilter
      const matchesSeverity = severityFilter === 'all' || incident.severity === severityFilter
      const matchesQuery = !query ||
        incident.title.toLowerCase().includes(query) ||
        (incident.summary ?? '').toLowerCase().includes(query)
      return matchesStatus && matchesSeverity && matchesQuery
    })
  }, [incidents, searchText, statusFilter, severityFilter])

  const openIncident = (incident: Incident) => {
    setDetails(emptyDetails)
    setRunDetails({})
    setDetailsLoading(true)
    setSelectedIncident(incident)
    setDetailTab('overview')
    setPlanTarget(serviceNames.get(incident.service_id ?? '') ?? 'order-service')
  }

  const closeIncident = () => {
    setSelectedIncident(null)
    setDetails(emptyDetails)
    setRunDetails({})
    setDetailsLoading(false)
  }

  const updateIncidentStatus = async (status: Incident['status']) => {
    if (!selectedIncident) return
    setSavingIncident(true)
    try {
      const updated = await apiRequest<Incident>(token, `/incidents/${encodeURIComponent(selectedIncident.id)}`, {
        method: 'PATCH',
        body: jsonBody({ expected_version: selectedIncident.version, status }),
      })
      setDetailsLoading(true)
      setSelectedIncident(updated)
      setIncidents((items) => items.map((item) => item.id === updated.id ? updated : item))
      setNotice(`Incident marked ${status}.`)
      refresh()
    } catch (error) {
      setNotice(errorText(error))
    } finally {
      setSavingIncident(false)
    }
  }

  const createIncident = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!projectId || !newIncidentTitle.trim()) return
    setSavingIncident(true)
    try {
      const created = await apiRequest<Incident>(token, `/projects/${encodeURIComponent(projectId)}/incidents`, {
        method: 'POST',
        body: jsonBody({
          title: newIncidentTitle.trim(),
          summary: newIncidentSummary.trim(),
          severity: newIncidentSeverity,
        }),
      })
      setShowNewIncident(false)
      setNewIncidentTitle('')
      setNewIncidentSummary('')
      setNotice('Incident created.')
      setDetails(emptyDetails)
      setRunDetails({})
      setDetailsLoading(true)
      setDetailTab('overview')
      setSelectedIncident(created)
      refresh()
    } catch (error) {
      setNotice(errorText(error))
    } finally {
      setSavingIncident(false)
    }
  }

  const runInvestigation = async () => {
    if (!selectedIncident) return
    setRunningInvestigation(true)
    try {
      const created = await apiRequest<AgentRun>(
        token,
        `/incidents/${encodeURIComponent(selectedIncident.id)}/agent-runs`,
        { method: 'POST', body: jsonBody({ max_steps: 6, timeout_seconds: 20 }) },
      )
      setDetails((current) => ({ ...current, runs: [created, ...current.runs] }))
      setNotice('Investigation queued. Gathering evidence…')
      setDetailTab('investigation')

      for (let attempt = 0; attempt < 30; attempt += 1) {
        const current = await apiRequest<AgentRunDetail>(token, `/agent-runs/${encodeURIComponent(created.id)}`)
        setRunDetails((items) => ({ ...items, [current.run.id]: current }))
        setDetails((items) => ({
          ...items,
          runs: [current.run, ...items.runs.filter((run) => run.id !== current.run.id)],
        }))
        if (terminalRunStatuses.has(current.run.status)) {
          setNotice(current.run.status === 'completed' ? 'Investigation completed.' : `Investigation ${current.run.status}.`)
          refresh()
          return
        }
        await new Promise((resolve) => window.setTimeout(resolve, 2000))
      }
      setNotice('Investigation is still running. Refresh the panel to check its status.')
    } catch (error) {
      setNotice(errorText(error))
    } finally {
      setRunningInvestigation(false)
    }
  }

  const loadRunSteps = async (runId: string) => {
    try {
      const detail = await apiRequest<AgentRunDetail>(token, `/agent-runs/${encodeURIComponent(runId)}`)
      setRunDetails((items) => ({ ...items, [runId]: detail }))
    } catch (error) {
      setNotice(errorText(error))
    }
  }

  const createRemediationPlan = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!selectedIncident || !planTitle.trim() || !planTarget.trim()) return
    setSavingPlan(true)
    try {
      const plan = await apiRequest<RemediationPlan>(
        token,
        `/incidents/${encodeURIComponent(selectedIncident.id)}/remediation-plans`,
        {
          method: 'POST',
          body: jsonBody({
            title: planTitle.trim(),
            summary: 'Created from the incident console. Approval and dry-run are required.',
            actions: [{ action_type: planActionType, target: planTarget.trim(), parameters: {} }],
          }),
        },
      )
      setDetails((current) => ({ ...current, plans: [plan, ...current.plans] }))
      setNotice('Remediation plan created in draft.')
    } catch (error) {
      setNotice(errorText(error))
    } finally {
      setSavingPlan(false)
    }
  }

  const approvePlan = async (plan: RemediationPlan) => {
    setSavingPlan(true)
    try {
      const updated = await apiRequest<RemediationPlan>(
        token,
        `/remediation-plans/${encodeURIComponent(plan.id)}/approve`,
        { method: 'POST', body: jsonBody({ note: 'Approved from the incident console.' }) },
      )
      setDetails((current) => ({
        ...current,
        plans: current.plans.map((item) => item.id === updated.id ? updated : item),
      }))
      setNotice('Plan approved. Run the dry-run when ready.')
    } catch (error) {
      setNotice(errorText(error))
    } finally {
      setSavingPlan(false)
    }
  }

  const dryRunPlan = async (plan: RemediationPlan) => {
    setSavingPlan(true)
    try {
      const updated = await apiRequest<RemediationPlan>(
        token,
        `/remediation-plans/${encodeURIComponent(plan.id)}/dry-run`,
        { method: 'POST', body: '{}' },
      )
      setDetails((current) => ({
        ...current,
        plans: current.plans.map((item) => item.id === updated.id ? updated : item),
      }))
      setNotice('Dry-run complete. No infrastructure changes were made.')
    } catch (error) {
      setNotice(errorText(error))
    } finally {
      setSavingPlan(false)
    }
  }

  const connectForm = (
    <div className="connect-screen">
      <div className="connect-card">
        <div className="brand-mark large"><Activity size={26} /></div>
        <div className="eyebrow">PROJECT ONE · INCIDENT INTELLIGENCE</div>
        <h1>See the whole incident.</h1>
        <p className="connect-copy">
          Connect to your self-hosted API to review incident signals, run evidence-backed investigations, and manage safe remediation dry-runs.
        </p>
        <form onSubmit={connect} className="connect-form">
          <label htmlFor="api-token">API bearer token</label>
          <div className="token-field">
            <LockKeyhole size={17} />
            <input
              id="api-token"
              type="password"
              autoComplete="current-password"
              placeholder="Paste your API token"
              value={tokenDraft}
              onChange={(event) => setTokenDraft(event.target.value)}
              required
            />
          </div>
          <button className="button primary wide" type="submit">
            Connect to platform <ArrowUpRight size={16} />
          </button>
        </form>
        <div className="connect-hint">
          <ShieldCheck size={16} />
          For local Compose, the development token is <code>project-one-dev-token</code>.
          The token is kept in this browser tab's session storage only.
        </div>
        {pageError && <div className="inline-error">{pageError}</div>}
      </div>
      <div className="connect-footer">SELF-HOSTED BY DESIGN <span>·</span> READ-ONLY INVESTIGATIONS <span>·</span> APPROVAL-GATED ACTIONS</div>
    </div>
  )

  if (!token) return connectForm

  const activeIncidentCount = incidents.filter((incident) => incident.status !== 'resolved').length
  const maxSeverityCount = Math.max(1, ...Object.values(dashboard?.incidents_by_severity ?? {}))

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <div className="sidebar-brand">
          <div className="brand-mark"><Activity size={20} /></div>
          <div><strong>project one</strong><span>incident intelligence</span></div>
        </div>

        <div className="workspace-picker">
          <label htmlFor="organization-select">WORKSPACE</label>
          <div className="select-wrap">
            <select
              id="organization-select"
              value={organizationId}
              onChange={(event) => changeOrganization(event.target.value)}
              disabled={loadingOrganizations || !organizations.length}
            >
              {organizations.map((organization) => (
                <option key={organization.id} value={organization.id}>{organization.name}</option>
              ))}
            </select>
            <ChevronDown size={15} />
          </div>
          <label htmlFor="project-select" className="project-label">PROJECT</label>
          <div className="select-wrap">
            <select
              id="project-select"
              value={projectId}
              onChange={(event) => changeProject(event.target.value)}
              disabled={loadingProjects || !projects.length}
            >
              {projects.map((project) => (
                <option key={project.id} value={project.id}>{project.name}</option>
              ))}
            </select>
            <ChevronDown size={15} />
          </div>
        </div>

        <div className="nav-caption">WORKSPACE</div>
        <nav className="sidebar-nav" aria-label="Main navigation">
          <button className={mainView === 'overview' ? 'nav-item active' : 'nav-item'} onClick={() => setMainView('overview')}>
            <LayoutDashboard size={17} /> Overview
          </button>
          <button className={mainView === 'incidents' ? 'nav-item active' : 'nav-item'} onClick={() => setMainView('incidents')}>
            <AlertTriangle size={17} /> Incident queue
            <span className="nav-count">{activeIncidentCount}</span>
          </button>
          <a className="nav-item" href="http://localhost:3000/d/project-one-store/project-one-sample-store" target="_blank" rel="noreferrer">
            <Activity size={17} /> Observability <ExternalLink size={13} className="nav-external" />
          </a>
        </nav>

        <div className="sidebar-bottom">
          <div className="system-status"><span className="status-dot" /> API connected</div>
          <button className="nav-item logout" onClick={disconnect}><LogOut size={16} /> Disconnect</button>
          <div className="user-chip">
            <div className="avatar">OP</div>
            <div><strong>Operator</strong><span>{selectedOrganization?.name ?? 'Connected workspace'}</span></div>
            <ShieldCheck size={16} />
          </div>
        </div>
      </aside>

      <main className="main-content">
        <header className="topbar">
          <div className="breadcrumbs">
            <span>Workspace</span><span className="crumb-separator">/</span>
            <strong>{selectedProject?.name ?? (loadingProjects ? 'Loading project…' : 'Select a project')}</strong>
          </div>
          <div className="topbar-actions">
            <span className="live-indicator"><span className="status-dot" /> Live data</span>
            <button className="icon-button" title="Refresh data" aria-label="Refresh data" onClick={refresh} disabled={loadingDashboard}>
              <RefreshCw size={17} className={loadingDashboard ? 'spin' : ''} />
            </button>
            <button className="button primary" onClick={() => setShowNewIncident(true)} disabled={!projectId}>
              <Plus size={16} /> New incident
            </button>
          </div>
        </header>

        <div className="page-body">
          {pageError && (
            <div className="page-error"><CircleAlert size={18} /><span>{pageError}</span>
              <button onClick={() => setPageError('')} aria-label="Dismiss error"><X size={15} /></button>
            </div>
          )}

          <section className="page-heading">
            <div>
              <div className="eyebrow">{mainView === 'overview' ? 'OPERATIONS OVERVIEW' : 'INCIDENT MANAGEMENT'}</div>
              <h1>{mainView === 'overview' ? 'Good evening, operator' : 'Incident queue'}</h1>
              <p>{mainView === 'overview'
                ? 'A real-time view of service health, active incidents, and investigation activity.'
                : 'Triage active incidents and open an incident to inspect its evidence and history.'}</p>
            </div>
            <div className="updated-note"><Clock3 size={14} /> {lastUpdated ? `Updated ${formatDate(lastUpdated)}` : 'Waiting for first sync'}</div>
          </section>

          <section className="stats-grid" aria-label="Incident summary">
            <StatCard label="Open incidents" value={dashboard?.open_incidents ?? 0} detail="Needs attention" icon={AlertTriangle} tone="red" />
            <StatCard label="Acknowledged" value={dashboard?.acknowledged_incidents ?? 0} detail="Being investigated" icon={Activity} tone="amber" />
            <StatCard label="Resolved · 24h" value={dashboard?.resolved_in_last_24_hours ?? 0} detail="Closed in the last day" icon={CheckCircle2} tone="green" />
            <StatCard label="Open alerts" value={dashboard?.open_alerts ?? 0} detail="Unlinked incoming signals" icon={Zap} tone="blue" />
          </section>

          {mainView === 'overview' && (
            <section className="overview-grid">
              <article className="panel severity-panel">
                <div className="panel-heading">
                  <div><div className="eyebrow">SIGNAL DISTRIBUTION</div><h2>Incidents by severity</h2></div>
                  <div className="panel-icon"><Activity size={17} /></div>
                </div>
                <div className="severity-chart">
                  {(['critical', 'high', 'medium', 'low', 'info'] as const).map((severity) => {
                    const count = dashboard?.incidents_by_severity[severity] ?? 0
                    return (
                      <div className="severity-line" key={severity}>
                        <span className={`severity-marker ${severity}`} />
                        <span className="severity-name">{severity}</span>
                        <div className="bar-track"><div className={`bar-fill ${severity}`} style={{ width: `${Math.max(count ? 5 : 0, (count / maxSeverityCount) * 100)}%` }} /></div>
                        <strong>{count}</strong>
                      </div>
                    )
                  })}
                </div>
                <div className="chart-footnote"><span className="status-dot" /> Severity totals reported by the API</div>
              </article>

              <article className="panel signal-panel">
                <div className="panel-heading">
                  <div><div className="eyebrow">INVESTIGATION SIGNALS</div><h2>Platform signals</h2></div>
                  <div className="panel-icon purple"><Sparkles size={17} /></div>
                </div>
                <div className="signal-rows">
                  <div className="signal-row"><div className="signal-icon purple"><Sparkles size={16} /></div><div><strong>Isolation Forest</strong><span>Anomaly detection active</span></div><span className="signal-state">ACTIVE</span></div>
                  <div className="signal-row"><div className="signal-icon blue"><GitBranch size={16} /></div><div><strong>Cross-signal correlation</strong><span>Metrics · logs · traces</span></div><span className="signal-state">ACTIVE</span></div>
                  <div className="signal-row"><div className="signal-icon green"><ShieldCheck size={16} /></div><div><strong>Remediation mode</strong><span>Approval + dry-run only</span></div><span className="signal-state guarded">SAFE</span></div>
                </div>
                <div className="signal-footnote"><TerminalSquare size={14} /> Investigation evidence is retained with each incident.</div>
              </article>
            </section>
          )}

          <section className="panel incident-panel">
            <div className="panel-heading incident-heading">
              <div>
                <div className="eyebrow">{mainView === 'overview' ? 'LIVE INCIDENTS' : 'TRIAGE WORKSPACE'}</div>
                <h2>{mainView === 'overview' ? 'Recent incidents' : 'All incidents'}</h2>
              </div>
              <div className="queue-actions">
                <label className="search-field">
                  <Search size={16} />
                  <input aria-label="Search incidents" placeholder="Search incidents…" value={searchText} onChange={(event) => setSearchText(event.target.value)} />
                </label>
                <label className="filter-select">
                  <span className="sr-only">Filter by status</span>
                  <select value={statusFilter} onChange={(event) => setStatusFilter(event.target.value)}>
                    <option value="all">All statuses</option>
                    <option value="open">Open</option>
                    <option value="acknowledged">Acknowledged</option>
                    <option value="resolved">Resolved</option>
                  </select>
                  <ChevronDown size={14} />
                </label>
                <label className="filter-select">
                  <span className="sr-only">Filter by severity</span>
                  <select value={severityFilter} onChange={(event) => setSeverityFilter(event.target.value)}>
                    <option value="all">All severity</option>
                    <option value="critical">Critical</option>
                    <option value="high">High</option>
                    <option value="medium">Medium</option>
                    <option value="low">Low</option>
                    <option value="info">Info</option>
                  </select>
                  <ChevronDown size={14} />
                </label>
              </div>
            </div>

            <div className="incident-table">
              <div className="incident-table-head">
                <span>INCIDENT</span><span>SERVICE</span><span>SEVERITY</span><span>STATUS</span><span>DETECTED</span><span>ALERTS</span>
              </div>
              {loadingDashboard && !incidents.length ? (
                <div className="empty-state"><LoaderCircle className="spin" size={22} /><span>Loading incident data…</span></div>
              ) : filteredIncidents.length ? filteredIncidents.map((incident) => (
                <button className="incident-row" key={incident.id} onClick={() => openIncident(incident)}>
                  <span className="incident-title-cell">
                    <span className={`incident-indicator ${incident.severity}`} />
                    <span className="incident-title-wrap">
                      <strong>{incident.title}</strong>
                      <small>{incident.summary || incident.id}</small>
                    </span>
                  </span>
                  <span className="service-cell">{serviceNames.get(incident.service_id ?? '') ?? '—'}</span>
                  <span><SeverityBadge severity={incident.severity} /></span>
                  <span><StatusBadge status={incident.status} /></span>
                  <span className="time-cell"><Clock3 size={13} />{elapsed(incident.detected_at)}</span>
                  <span className="alert-count">{incident.alert_count}</span>
                </button>
              )) : (
                <div className="empty-state">
                  <div className="empty-icon"><FileSearch size={22} /></div>
                  <strong>{incidents.length ? 'No incidents match these filters' : 'No incidents in this project yet'}</strong>
                  <span>{incidents.length ? 'Adjust the search or filters to see more results.' : 'Create an incident or generate sample traffic to get started.'}</span>
                  {incidents.length > 0 && <button className="text-button" onClick={() => { setSearchText(''); setStatusFilter('all'); setSeverityFilter('all') }}>Clear filters</button>}
                </div>
              )}
            </div>
            <div className="table-footer">
              <span>Showing <strong>{filteredIncidents.length}</strong> of <strong>{incidents.length}</strong> incidents</span>
              <span>Auto-refreshes every 30 seconds</span>
            </div>
          </section>

          <footer className="page-footer">
            <span>Project One Incident Intelligence</span>
            <span>Investigations are evidence-ranked leads, not proof of root cause.</span>
          </footer>
        </div>
      </main>

      {selectedIncident && (
        <div className="drawer-backdrop" onMouseDown={(event) => {
          if (event.target === event.currentTarget) closeIncident()
        }}>
          <aside className="incident-drawer" role="dialog" aria-modal="true" aria-labelledby="drawer-title">
            <div className="drawer-header">
              <div>
                <div className="eyebrow">INCIDENT DETAIL <span className="drawer-id">· {selectedIncident.id.slice(0, 8)}</span></div>
                <h2 id="drawer-title">{selectedIncident.title}</h2>
              </div>
              <button className="icon-button" aria-label="Close incident detail" onClick={closeIncident}><X size={18} /></button>
            </div>
            <div className="drawer-meta">
              <SeverityBadge severity={selectedIncident.severity} />
              <StatusBadge status={selectedIncident.status} />
              <span className="drawer-detected"><Clock3 size={13} /> Detected {formatDate(selectedIncident.detected_at)}</span>
            </div>
            <p className="drawer-summary">{selectedIncident.summary || 'No incident summary was provided.'}</p>
            <div className="drawer-actions">
              {selectedIncident.status === 'open' && (
                <button className="button secondary" onClick={() => void updateIncidentStatus('acknowledged')} disabled={savingIncident}>
                  <Check size={15} /> Acknowledge
                </button>
              )}
              {selectedIncident.status !== 'resolved' && (
                <button className="button quiet" onClick={() => void updateIncidentStatus('resolved')} disabled={savingIncident}>
                  <CheckCircle2 size={15} /> Resolve
                </button>
              )}
              {selectedIncident.status === 'resolved' && (
                <button className="button secondary" onClick={() => void updateIncidentStatus('open')} disabled={savingIncident}>
                  <RotateCcw size={15} /> Reopen
                </button>
              )}
            </div>

            <div className="detail-tabs" role="tablist" aria-label="Incident details">
              {([
                ['overview', 'Overview', LayoutDashboard],
                ['investigation', 'Investigation', Sparkles],
                ['evidence', 'Evidence', FileSearch],
                ['timeline', 'Timeline', Clock3],
                ['remediation', 'Remediation', ShieldCheck],
              ] as const).map(([tab, label, Icon]) => (
                <button
                  key={tab}
                  role="tab"
                  aria-selected={detailTab === tab}
                  className={detailTab === tab ? 'detail-tab active' : 'detail-tab'}
                  onClick={() => setDetailTab(tab)}
                >
                  <Icon size={15} /><span>{label}</span>
                  {tab === 'evidence' && details.evidence.length > 0 && <span className="tab-count">{details.evidence.length}</span>}
                </button>
              ))}
            </div>

            <div className="drawer-content">
              {detailsLoading && <div className="drawer-loading"><LoaderCircle className="spin" size={18} /> Loading incident context…</div>}
              {!!details.errors.length && <div className="detail-error">{details.errors.join(' · ')}</div>}
              {!detailsLoading && detailTab === 'overview' && (
                <div className="detail-section">
                  <div className="detail-kpis">
                    <div><span>Service</span><strong>{serviceNames.get(selectedIncident.service_id ?? '') ?? 'Unassigned'}</strong></div>
                    <div><span>Linked alerts</span><strong>{selectedIncident.alert_count}</strong></div>
                    <div><span>Version</span><strong>v{selectedIncident.version}</strong></div>
                  </div>
                  <div className="subsection-heading"><h3>Investigation context</h3><span>{details.intelligence?.method?.replaceAll('_', ' ') ?? 'Loading context'}</span></div>
                  {details.intelligence ? (
                    <>
                      <div className="context-grid">
                        <ContextCard icon={GitBranch} label="Recent deployments" count={details.intelligence.recent_deployments.length} />
                        <ContextCard icon={FileSearch} label="Similar incidents" count={details.intelligence.similar_incidents.length} />
                        <ContextCard icon={BookOpen} label="Runbooks" count={details.intelligence.runbook_recommendations.length} />
                        <ContextCard icon={Activity} label="Evidence items" count={details.intelligence.evidence.length} />
                      </div>
                      <p className="disclaimer">{details.intelligence.disclaimer}</p>
                    </>
                  ) : !detailsLoading && <p className="muted-copy">Investigation context is not available yet.</p>}
                  <div className="subsection-heading"><h3>Latest activity</h3><button className="text-button" onClick={() => setDetailTab('timeline')}>View timeline</button></div>
                  {details.timeline.slice(-3).reverse().map((entry) => (
                    <div className="mini-event" key={entry.id}>
                      <span className="timeline-dot" />
                      <div><strong>{entry.message || entry.event_type.replaceAll('_', ' ')}</strong><span>{formatDate(entry.created_at)}</span></div>
                    </div>
                  ))}
                  {!details.timeline.length && !detailsLoading && <p className="muted-copy">No timeline events yet.</p>}
                </div>
              )}

              {!detailsLoading && detailTab === 'investigation' && (
                <div className="detail-section">
                  <div className="tab-intro">
                    <div><div className="eyebrow">BOUNDED AGENT WORKFLOW</div><h3>Evidence-backed investigation</h3></div>
                    <button className="button primary" onClick={() => void runInvestigation()} disabled={runningInvestigation}>
                      {runningInvestigation ? <LoaderCircle className="spin" size={15} /> : <Sparkles size={15} />}
                      {runningInvestigation ? 'Investigating…' : 'Run investigation'}
                    </button>
                  </div>
                  <div className="guardrail-note"><ShieldCheck size={16} /><span>Read-only tools. Findings are hypotheses, not a root-cause verdict.</span></div>
                  {details.runs.map((run) => (
                    <AgentRunCard
                      key={run.id}
                      run={run}
                      detail={runDetails[run.id]}
                      onLoadSteps={() => void loadRunSteps(run.id)}
                    />
                  ))}
                  {!details.runs.length && <EmptyDetail icon={Sparkles} title="No investigations yet" text="Run the bounded workflow to analyze this incident against persisted deployment, incident, knowledge, and telemetry evidence." />}
                </div>
              )}

              {!detailsLoading && detailTab === 'evidence' && (
                <div className="detail-section">
                  <div className="subsection-heading"><h3>Attached evidence</h3><span>{details.evidence.length} records</span></div>
                  {details.evidence.map((item) => (
                    <article className="evidence-card" key={item.id}>
                      <div className="evidence-card-top"><span className={`evidence-type ${item.evidence_type}`}>{item.evidence_type}</span><span>{formatDate(item.created_at)}</span></div>
                      <h4>{item.title}</h4>
                      {item.content && <p>{item.content}</p>}
                      {item.source_uri && (safeExternalUrl(item.source_uri)
                        ? <a className="evidence-link" href={safeExternalUrl(item.source_uri) ?? undefined} target="_blank" rel="noopener noreferrer">{item.source_uri}<ExternalLink size={13} /></a>
                        : <span className="evidence-link invalid">{item.source_uri}</span>)}
                      {hasContent(item.metadata) && <details><summary>Metadata</summary><JsonPanel value={item.metadata} /></details>}
                    </article>
                  ))}
                  {!details.evidence.length && <EmptyDetail icon={FileSearch} title="No attached evidence" text="Telemetry detections and investigation runs can add evidence to this incident." />}
                </div>
              )}

              {!detailsLoading && detailTab === 'timeline' && (
                <div className="detail-section">
                  <div className="subsection-heading"><h3>Incident timeline</h3><span>{details.timeline.length} events</span></div>
                  {details.timeline.map((entry) => (
                    <article className="timeline-event" key={entry.id}>
                      <div className="timeline-rail"><span className="timeline-dot" /></div>
                      <div className="timeline-event-body">
                        <div className="timeline-event-heading"><strong>{entry.message || entry.event_type.replaceAll('_', ' ')}</strong><span>{formatDate(entry.created_at)}</span></div>
                        <div className="timeline-event-meta">{entry.event_type.replaceAll('_', ' ')} <span>·</span> {entry.actor_type}</div>
                        {hasContent(entry.data) && <details><summary>Event data</summary><JsonPanel value={entry.data} /></details>}
                      </div>
                    </article>
                  ))}
                  {!details.timeline.length && <EmptyDetail icon={Clock3} title="Timeline is empty" text="Lifecycle changes, investigation requests, and remediation decisions appear here." />}
                </div>
              )}

              {!detailsLoading && detailTab === 'remediation' && (
                <div className="detail-section">
                  <div className="guardrail-note"><ShieldCheck size={16} /><span>Approval is explicit. Dry-run validates the plan but does not change infrastructure.</span></div>
                  <form className="plan-form" onSubmit={(event) => void createRemediationPlan(event)}>
                    <div className="subsection-heading"><h3>Draft a remediation plan</h3></div>
                    <label>Plan title<input value={planTitle} onChange={(event) => setPlanTitle(event.target.value)} required maxLength={200} /></label>
                    <div className="form-row">
                      <label>Action
                        <select value={planActionType} onChange={(event) => setPlanActionType(event.target.value)}>
                          <option value="restart_service">Restart service</option>
                          <option value="scale_service">Scale service</option>
                          <option value="rollback_deployment">Rollback deployment</option>
                          <option value="create_remediation_ticket">Create ticket</option>
                        </select>
                      </label>
                      <label>Target<input value={planTarget} onChange={(event) => setPlanTarget(event.target.value)} required maxLength={200} /></label>
                    </div>
                    <button className="button secondary" type="submit" disabled={savingPlan}><Plus size={15} /> Create draft</button>
                  </form>
                  <div className="subsection-heading plans-heading"><h3>Existing plans</h3><span>{details.plans.length}</span></div>
                  {details.plans.map((plan) => (
                    <article className="plan-card" key={plan.id}>
                      <div className="plan-card-heading"><div><h4>{plan.title}</h4><span>{plan.summary || 'No summary provided'}</span></div><StatusBadge status={plan.status} /></div>
                      <div className="plan-actions-list">
                        {plan.actions.map((action, index) => <span key={`${action.action_type}-${index}`}>{action.action_type.replaceAll('_', ' ')} <b>→</b> {action.target}</span>)}
                      </div>
                      <div className="plan-card-footer">
                        <span>Created {formatDate(plan.created_at)}</span>
                        {plan.status === 'draft' && <button className="button secondary small" onClick={() => void approvePlan(plan)} disabled={savingPlan}><Check size={14} /> Approve</button>}
                        {plan.status === 'approved' && <button className="button primary small" onClick={() => void dryRunPlan(plan)} disabled={savingPlan}><ShieldCheck size={14} /> Run dry-run</button>}
                        {plan.status === 'dry_run' && <span className="safe-complete"><CheckCircle2 size={14} /> Simulated · no side effects</span>}
                      </div>
                      {hasContent(plan.result) && <details className="plan-result"><summary>Dry-run result</summary><JsonPanel value={plan.result} /></details>}
                    </article>
                  ))}
                  {!details.plans.length && <EmptyDetail icon={ShieldCheck} title="No remediation plans" text="Draft an action, review it, approve it explicitly, and run a safe dry-run." />}
                </div>
              )}
            </div>
            <div className="drawer-footer"><span><ShieldCheck size={14} /> Audited incident workflow</span><span>v{selectedIncident.version}</span></div>
          </aside>
        </div>
      )}

      {showNewIncident && (
        <div className="modal-backdrop" onMouseDown={(event) => {
          if (event.target === event.currentTarget) setShowNewIncident(false)
        }}>
          <section className="new-incident-modal" role="dialog" aria-modal="true" aria-labelledby="new-incident-title">
            <div className="modal-heading">
              <div><div className="eyebrow">INCIDENT MANAGEMENT</div><h2 id="new-incident-title">Create incident</h2></div>
              <button className="icon-button" aria-label="Close" onClick={() => setShowNewIncident(false)}><X size={18} /></button>
            </div>
            <form className="new-incident-form" onSubmit={(event) => void createIncident(event)}>
              <label>Title<input autoFocus value={newIncidentTitle} onChange={(event) => setNewIncidentTitle(event.target.value)} placeholder="e.g. Elevated API latency" required maxLength={200} /></label>
              <label>Summary<textarea value={newIncidentSummary} onChange={(event) => setNewIncidentSummary(event.target.value)} placeholder="What are you observing?" rows={4} maxLength={5000} /></label>
              <label>Severity<select value={newIncidentSeverity} onChange={(event) => setNewIncidentSeverity(event.target.value)}>
                <option value="critical">Critical</option><option value="high">High</option><option value="medium">Medium</option><option value="low">Low</option><option value="info">Info</option>
              </select></label>
              <div className="modal-actions"><button className="button quiet" type="button" onClick={() => setShowNewIncident(false)}>Cancel</button><button className="button primary" type="submit" disabled={savingIncident}><Plus size={15} /> Create incident</button></div>
            </form>
          </section>
        </div>
      )}

      {notice && <div className="toast" role="status"><CheckCircle2 size={16} />{notice}<button onClick={() => setNotice('')} aria-label="Dismiss"><X size={14} /></button></div>}
    </div>
  )
}

function ContextCard({ icon: Icon, label, count }: { icon: LucideIcon; label: string; count: number }) {
  return <div className="context-card"><Icon size={16} /><span>{label}</span><strong>{count}</strong></div>
}

function EmptyDetail({ icon: Icon, title, text }: { icon: LucideIcon; title: string; text: string }) {
  return <div className="empty-detail"><div><Icon size={20} /></div><strong>{title}</strong><span>{text}</span></div>
}

function AgentRunCard({
  run,
  detail,
  onLoadSteps,
}: {
  run: AgentRun
  detail?: AgentRunDetail
  onLoadSteps: () => void
}) {
  const report = run.result
  return (
    <article className="run-card">
      <div className="run-card-heading">
        <div className="run-icon"><Sparkles size={16} /></div>
        <div className="run-title"><strong>{report?.title ?? 'Incident investigation'}</strong><span>{formatDate(run.created_at)} · {run.max_steps} bounded steps</span></div>
        <StatusBadge status={run.status} />
      </div>
      {report ? (
        <div className="run-report">
          {report.disclaimer && <p className="disclaimer">{report.disclaimer}</p>}
          {report.root_cause_conclusion && <div className="conclusion-note"><CircleAlert size={15} /><span>Root cause: <strong>{report.root_cause_conclusion.replaceAll('_', ' ')}</strong></span></div>}
          {!!report.observations?.length && <div className="finding-list">{report.observations.map((observation, index) => <div className="finding-item" key={`${index}-${observation}`}><span className="finding-bullet" />{observation}</div>)}</div>}
          {!!report.telemetry_findings?.length && (
            <div className="telemetry-findings">
              <div className="finding-heading"><Activity size={14} /> Telemetry findings</div>
              {report.telemetry_findings.map((finding, index) => (
                <div className="telemetry-finding" key={`${finding.evidence_id ?? 'finding'}-${index}`}>
                  <strong>{finding.title ?? finding.rule ?? 'Anomaly signal'}</strong>
                  <span>{finding.correlated_log_count ?? 0} correlated logs · {finding.correlated_trace_count ?? 0} traces</span>
                  {finding.features && <JsonPanel value={finding.features} />}
                  {!!finding.correlated_logs?.length && (
                    <details className="correlated-signals">
                      <summary>{finding.correlated_logs.length} correlated log entries</summary>
                      {finding.correlated_logs.map((entry, logIndex) => <JsonPanel key={logIndex} value={entry} />)}
                    </details>
                  )}
                  {!!finding.correlated_traces?.length && (
                    <details className="correlated-signals">
                      <summary>{finding.correlated_traces.length} correlated traces</summary>
                      {finding.correlated_traces.map((entry, traceIndex) => <JsonPanel key={traceIndex} value={entry} />)}
                    </details>
                  )}
                </div>
              ))}
            </div>
          )}
          {!!report.hypotheses?.length && (
            <div className="hypothesis-list">
              <div className="finding-heading"><BookOpen size={14} /> Hypotheses · low confidence</div>
              {report.hypotheses.map((hypothesis, index) => (
                <div className="hypothesis-item" key={`${hypothesis.title ?? 'hypothesis'}-${index}`}>
                  <strong>{hypothesis.title ?? hypothesis.explanation ?? 'Investigation lead'}</strong>
                  {hypothesis.confidence && <span className="confidence-tag">{hypothesis.confidence} confidence</span>}
                  {!!hypothesis.evidence_ids?.length && <small>Evidence: {hypothesis.evidence_ids.join(', ')}</small>}
                </div>
              ))}
            </div>
          )}
          {!!report.source_ids?.length && <div className="source-list">Sources: {report.source_ids.join(' · ')}</div>}
        </div>
      ) : run.error ? <div className="inline-error">{run.error}</div> : <div className="run-pending"><LoaderCircle className="spin" size={15} /> The worker is processing this investigation.</div>}
      <div className="run-card-footer">
        <span>Run ID {run.id.slice(0, 8)}</span>
        {detail?.steps.length ? <span>{detail.steps.length} steps recorded</span> : <button className="text-button" onClick={onLoadSteps}>Load step details</button>}
      </div>
      {!!detail?.steps.length && (
        <div className="step-list">
          {detail.steps.map((step) => (
            <details key={step.id} className="step-item">
              <summary><span className="step-number">{step.step_number}</span><strong>{step.tool_name.replaceAll('_', ' ')}</strong><StatusBadge status={step.status} /><span>{step.duration_ms}ms</span></summary>
              <JsonPanel value={step.output} />
            </details>
          ))}
        </div>
      )}
    </article>
  )
}

export default App
