// Architecture and invariants: docs/reference/dense-operator-web-ui/README.md
import { Route, Routes } from 'react-router-dom'
import { LiveEventsProvider } from './api/liveEvents'
import { SidebarProvider } from './design-system/SidebarContext'
import BoardPage from './pages/BoardPage'
import SidingsPage from './pages/SidingsPage'
import { FeedbackRoute } from './pages/FeedbackPage'
import { OutboxRoute } from './pages/OutboxPage'
import { RoadmapRoute } from './pages/RoadmapPage'
import { SurveysRoute } from './pages/SurveysPage'
import TicketPage from './pages/TicketPage'

// Route surface mirrors the Go Web UI URLs. Routes without a page yet render
// the placeholder shell.
export function Placeholder({ name }: { name: string }) {
  return (
    <main>
      <h1>Flapboard</h1>
      <p>{name} is not built yet.</p>
    </main>
  )
}

// The router-root stream and sidebar counts live above <Routes>, so one /v1/events connection
// survives every route change within the tab.
export default function App() {
  return (
    <LiveEventsProvider>
      <SidebarProvider>
        <Routes>
          <Route path="/" element={<BoardPage />} />
          <Route path="/tickets/:id" element={<TicketPage />} />
          <Route path="/sidings" element={<SidingsPage />} />
          <Route path="/external" element={<SidingsPage />} />
          <Route path="/surveys" element={<SurveysRoute />} />
          <Route path="/outbox" element={<OutboxRoute />} />
          <Route path="/roadmap" element={<RoadmapRoute />} />
          <Route path="/projects/:slug/roadmap" element={<RoadmapRoute />} />
          <Route path="/feedback" element={<FeedbackRoute />} />
          <Route path="*" element={<Placeholder name="Not found" />} />
        </Routes>
      </SidebarProvider>
    </LiveEventsProvider>
  )
}
