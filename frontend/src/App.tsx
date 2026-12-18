import { Route, Routes } from 'react-router-dom'
import { FeedbackRoute } from './pages/FeedbackPage'
import { OutboxRoute } from './pages/OutboxPage'
import { RoadmapRoute } from './pages/RoadmapPage'
import { SurveysRoute } from './pages/SurveysPage'
import TicketPage from './pages/TicketPage'

// Route surface mirrors the Go Web UI URLs. Pages land in later fe-* tasks;
// routes without a page yet render the placeholder shell.
export function Placeholder({ name }: { name: string }) {
  return (
    <main>
      <h1>Flapboard</h1>
      <p>{name} is not built yet.</p>
    </main>
  )
}

export default function App() {
  return (
    <Routes>
      <Route path="/" element={<Placeholder name="Concourse board" />} />
      <Route path="/tickets/:id" element={<TicketPage />} />
      <Route path="/sidings" element={<Placeholder name="Sidings" />} />
      <Route path="/external" element={<Placeholder name="Sidings" />} />
      <Route path="/surveys" element={<SurveysRoute />} />
      <Route path="/outbox" element={<OutboxRoute />} />
      <Route path="/roadmap" element={<RoadmapRoute />} />
      <Route path="/feedback" element={<FeedbackRoute />} />
      <Route path="*" element={<Placeholder name="Not found" />} />
    </Routes>
  )
}
