# Dev loop for `just dev` (overmind). The Go backend serves the API and /ui/*
# (air rebuilds it on change); Vite serves the SPA with HMR and proxies /v1 and /ui
# to the backend. `just dev` exports FLAPBOARD_BIND and FLAPBOARD_BACKEND.
backend: air -c .air.toml -- --bind "${FLAPBOARD_BIND:-127.0.0.1:8312}"
frontend: npm run dev -w frontend
