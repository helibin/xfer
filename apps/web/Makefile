.DEFAULT_GOAL := help

.PHONY: help install dev build preview deploy

help:
	@printf '%s\n' 'make install  Install web dependencies' \
		'make dev      Start Vite dev server' \
		'make build    Build the static website' \
		'make preview  Preview the production build' \
		'make deploy   Deploy to Cloudflare Workers'

install:
	npm install

dev:
	npm run dev

build:
	npm run build
	XFER_RELEASE_BASE_URL="$${XFER_RELEASE_BASE_URL:-http://localhost:4173/releases}" sh scripts/render-install.sh
	@if [ -d ../../dist/releases/latest ]; then cp -R ../../dist/releases dist/; fi

preview:
	npm run preview

deploy:
	XFER_RELEASE_BASE_URL="$${XFER_RELEASE_BASE_URL:-https://xfer.vlb.cn/releases}" make build
	pnpx wrangler@4.165.0 deploy
