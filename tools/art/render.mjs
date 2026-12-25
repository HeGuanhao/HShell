import {Resvg} from '@resvg/resvg-js'
import {readFileSync,writeFileSync,mkdirSync} from 'node:fs'
import {render} from 'preact-render-to-string'
import {h} from 'preact'
import * as lucide from 'lucide-preact'
const target='native/assets/'
mkdirSync(target,{recursive:true})
// A single high-resolution alpha mask. HShell tints and caches each glyph
// at the destination DPI, so no browser or runtime SVG library is needed.
const icons=readFileSync(target+'icons.txt','utf8').trim().split(/\s+/)
const side=48
let sheet='<svg xmlns="http://www.w3.org/2000/svg" width="'+icons.length*side+'" height="'+side+'">'
for (const [i,name] of icons.entries()) {
  if(!lucide[name]) throw Error('unknown icon '+name)
  const fill=name==='Folder'||name==='FolderOpen'?{fill:'#fff',fillOpacity:0.39}:{}
  const icon=render(h(lucide[name],{size:side,color:'#fff',strokeWidth:1.85,...fill}))
  sheet+=icon.replace('<svg ','<svg x="'+i*side+'" ')
}
writeFileSync(target+'icons.png',new Resvg(sheet+'</svg>').render().asPng())
let source=readFileSync('tools/art/harbor.svg','utf8').replace('</svg>','<defs><linearGradient id="shade"><stop stop-color="#0c1d34"/><stop offset=".23" stop-color="#0c1e36" stop-opacity=".92"/><stop offset=".4" stop-color="#0d213b" stop-opacity=".82"/><stop offset=".61" stop-color="#0c2039" stop-opacity=".35"/><stop offset=".9" stop-color="#102740" stop-opacity=".04"/></linearGradient></defs><rect width="1200" height="580" fill="url(#shade)"/></svg>')
writeFileSync(target+'harbor.png',new Resvg(source).render().asPng())
