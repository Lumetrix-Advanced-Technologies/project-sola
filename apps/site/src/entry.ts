// The build's only entry: it pulls site.css (and the self-hosted fonts it imports) through Vite for hashing. The
// pages carry no script; prerender/plugin.ts drops this chunk and links the CSS from every pre-rendered page.
import './site.css'
