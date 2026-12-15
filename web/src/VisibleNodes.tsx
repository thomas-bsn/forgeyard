import { useEffect, useState } from 'react'
import { api, errorMessage, type VisibleNode } from './api'
import { formatBytes, since } from './ui'
import { t } from './i18n'

export default function VisibleNodes() {
  const [nodes, setNodes] = useState<VisibleNode[] | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let live = true
    const load = () => api.visibleNodes().then((value) => {
      if (live) { setNodes(value); setError('') }
    }, (err) => { if (live) setError(errorMessage(err)) })
    load()
    const timer = setInterval(load, 5000)
    return () => { live = false; clearInterval(timer) }
  }, [])

  return <section className="section">
    <div className="toolbar"><h1 className="toolbar-title">{t('Nodes')} <span className="muted">{t('Machines de l’instance')}</span></h1></div>
    <p className="muted">{t('État et capacité des machines. Cette page est en lecture seule.')}</p>
    {error && <p className="error">{error}</p>}
    {nodes?.length === 0 && <div className="empty-state"><strong>{t('Aucun node')}</strong></div>}
    {nodes && nodes.length > 0 && <div className="node-grid">{nodes.map((node) => <article className="card node-card" key={node.id}>
      <div className="node-card-head"><strong>{node.name}</strong><span className={`badge ${node.state === 'online' ? 'green' : ''}`}>{node.state === 'online' ? t('En ligne') : node.state === 'pending' ? t('En attente') : t('Hors ligne')}</span></div>
      <p>{[node.os, node.arch, node.dockerVersion && `Docker ${node.dockerVersion}`].filter(Boolean).join(' · ') || t('Informations système indisponibles')}</p>
      <dl className="node-facts"><div><dt>{t('Processeurs')}</dt><dd>{node.cpus || '—'}</dd></div><div><dt>{t('Mémoire')}</dt><dd>{formatBytes(node.memoryBytes)}</dd></div><div><dt>{t('Disque')}</dt><dd>{formatBytes(node.diskBytes)}</dd></div>
        {node.metrics && <><div><dt>{t('CPU utilisé')}</dt><dd>{node.metrics.cpuPercent.toFixed(1)}%</dd></div><div><dt>{t('Mémoire utilisée')}</dt><dd>{formatBytes(node.metrics.memoryUsedBytes)}</dd></div><div><dt>{t('Apps actives')}</dt><dd>{node.metrics.containersRunning}</dd></div></>}
      </dl>
      <small className="muted">{node.lastSeenAt ? t('Vu {since}', { since: since(node.lastSeenAt) }) : t('Aucun signal reçu')}</small>
    </article>)}</div>}
  </section>
}
