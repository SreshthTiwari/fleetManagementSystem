import { useEffect, useRef } from 'react'
import L from 'leaflet'
import { nearest } from '../lib'
import { STATUS_COLOR, type Trip, type Vehicle } from '../types'

/**
 * A single-canvas Leaflet layer. Drawing 10k+ vehicles as individual markers is
 * far too slow, so all points are painted onto one canvas that is redrawn on
 * pan/zoom and whenever the data tick changes.
 */
class VehicleLayer extends L.Layer {
  private canvas!: HTMLCanvasElement
  private map!: L.Map
  private table: Map<string, Vehicle>
  private selected: string | null = null
  private highlight = new Set<string>()
  private raf = 0

  constructor(table: Map<string, Vehicle>) {
    super()
    this.table = table
  }

  onAdd(map: L.Map) {
    this.map = map
    this.canvas = L.DomUtil.create('canvas', 'leaflet-zoom-animated') as HTMLCanvasElement
    this.canvas.style.pointerEvents = 'none'
    map.getPanes().overlayPane.appendChild(this.canvas)
    map.on('moveend zoomend resize', this.reset, this)
    this.reset()
    return this
  }

  onRemove(map: L.Map) {
    map.off('moveend zoomend resize', this.reset, this)
    this.canvas.remove()
    cancelAnimationFrame(this.raf)
    return this
  }

  setSelected(id: string | null) {
    this.selected = id
    this.schedule()
  }

  setHighlight(ids: string[]) {
    this.highlight = new Set(ids)
    this.schedule()
  }

  project(lat: number, lon: number) {
    return this.map.latLngToContainerPoint([lat, lon])
  }

  private reset() {
    const size = this.map.getSize()
    const dpr = window.devicePixelRatio || 1
    this.canvas.width = size.x * dpr
    this.canvas.height = size.y * dpr
    this.canvas.style.width = `${size.x}px`
    this.canvas.style.height = `${size.y}px`
    L.DomUtil.setPosition(this.canvas, this.map.containerPointToLayerPoint([0, 0]))
    this.schedule()
  }

  schedule() {
    if (this.raf) return
    this.raf = requestAnimationFrame(() => {
      this.raf = 0
      this.draw()
    })
  }

  private draw() {
    if (!this.map) return
    const dpr = window.devicePixelRatio || 1
    const ctx = this.canvas.getContext('2d')!
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.clearRect(0, 0, this.canvas.width, this.canvas.height)
    const size = this.map.getSize()
    const r = Math.max(2, Math.min(6, (this.map.getZoom() - 9) * 1.1))
    ctx.strokeStyle = 'rgba(255,255,255,0.95)'
    ctx.lineWidth = 1
    for (const v of this.table.values()) {
      const p = this.project(v.lat, v.lon)
      if (p.x < -8 || p.y < -8 || p.x > size.x + 8 || p.y > size.y + 8) continue
      ctx.fillStyle = STATUS_COLOR[v.status]
      ctx.globalAlpha = v.status === 'offline' ? 0.55 : 0.9
      ctx.fillRect(p.x - r, p.y - r, r * 2, r * 2)
      ctx.strokeRect(p.x - r, p.y - r, r * 2, r * 2)
    }
    ctx.globalAlpha = 1
    const ring = (id: string, color: string, width: number, extra: number) => {
      const v = this.table.get(id)
      if (!v) return
      const p = this.project(v.lat, v.lon)
      ctx.strokeStyle = color
      ctx.lineWidth = width
      ctx.beginPath()
      ctx.arc(p.x, p.y, r + extra, 0, Math.PI * 2)
      ctx.stroke()
    }
    this.highlight.forEach((id) => ring(id, '#d63a2f', 2.5, 5))
    if (this.selected) ring(this.selected, '#1a1a1a', 2.5, 7)
  }
}

interface Props {
  vehicles: Map<string, Vehicle>
  tick: number
  selected: string | null
  highlight: string[]
  onSelect: (id: string | null) => void
  rideMode: boolean
  onRidePoints: (pickup: L.LatLng, drop: L.LatLng) => void
  lastTrip: Trip | null
}

export default function MapView({ vehicles, tick, selected, highlight, onSelect, rideMode, onRidePoints, lastTrip }: Props) {
  const el = useRef<HTMLDivElement>(null)
  const map = useRef<L.Map | null>(null)
  const layer = useRef<VehicleLayer | null>(null)
  const overlay = useRef<L.LayerGroup | null>(null)
  const picks = useRef<L.LatLng[]>([])
  const rideRef = useRef({ rideMode, onRidePoints, onSelect })
  rideRef.current = { rideMode, onRidePoints, onSelect }

  useEffect(() => {
    const m = L.map(el.current!, { center: [37.762, -122.447], zoom: 13, zoomControl: true, preferCanvas: true })
    // CARTO's dark tiles now require an API key, so use OpenStreetMap tiles and soften
    // them with a CSS filter (see .soft-tiles in index.css). Fine for a low-traffic demo; use a
    // keyed provider for real traffic (OSM tile usage policy).
    L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', {
      attribution: '© OpenStreetMap contributors', maxZoom: 19, className: 'soft-tiles',
    }).addTo(m)
    const vl = new VehicleLayer(vehicles)
    vl.addTo(m)
    const og = L.layerGroup().addTo(m)
    m.on('click', (e: L.LeafletMouseEvent) => {
      const { rideMode, onRidePoints, onSelect } = rideRef.current
      if (rideMode) {
        picks.current.push(e.latlng)
        og.clearLayers()
        picks.current.forEach((p, i) => L.circleMarker(p, { radius: 7, color: i === 0 ? '#1f9d55' : '#d63a2f', fillOpacity: 0.9 }).addTo(og))
        if (picks.current.length === 2) {
          onRidePoints(picks.current[0], picks.current[1])
          picks.current = []
        }
        return
      }
      const hit = nearest(vehicles, (la, lo) => vl.project(la, lo), e.containerPoint.x, e.containerPoint.y, 9)
      onSelect(hit ? hit.id : null)
    })
    map.current = m
    layer.current = vl
    overlay.current = og
    return () => {
      m.remove()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => layer.current?.schedule(), [tick])
  useEffect(() => layer.current?.setSelected(selected), [selected])
  useEffect(() => layer.current?.setHighlight(highlight), [highlight])
  useEffect(() => {
    if (!rideMode) {
      picks.current = []
      if (!lastTrip) overlay.current?.clearLayers()
    }
  }, [rideMode, lastTrip])
  useEffect(() => {
    if (!lastTrip || !overlay.current) return
    overlay.current.clearLayers()
    const a = L.latLng(lastTrip.pickup_lat, lastTrip.pickup_lon)
    const b = L.latLng(lastTrip.drop_lat, lastTrip.drop_lon)
    L.polyline([a, b], { color: '#1a1a1a', weight: 2, dashArray: '6 6' }).addTo(overlay.current)
    L.circleMarker(a, { radius: 7, color: '#1f9d55' }).addTo(overlay.current)
    L.circleMarker(b, { radius: 7, color: '#d63a2f' }).addTo(overlay.current)
    const v = lastTrip.vehicle_id ? vehicles.get(lastTrip.vehicle_id) : undefined
    if (v) L.polyline([[v.lat, v.lon], a], { color: '#e8960c', weight: 2 }).addTo(overlay.current)
  }, [lastTrip, vehicles])

  return <div ref={el} className={`h-full w-full ${rideMode ? 'cursor-crosshair' : ''}`} />
}
