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

// Both presets use the same geometry. Bake the daylight variant here so
// Win32 only needs to decode one wallpaper at a time.
const daylight = {
  '0d1f3a':'86c7f1', '1c4771':'c2e4f9', '4384a4':'fff2cf', 'eeac87':'ffdba7',
  '41769a':'78bede', '214b71':'5dabc9', '112a47':'4586ad', '6997b8':'edfcff',
  '386688':'a4c7d9', '285071':'74a1be', '1c3c5d':'85b3ce', '142f4f':'609abb',
  '0e2740':'52798d', '112a46':'397570', '102943':'4a8088', '345069':'79a794',
  '0a2038':'2a5d63', '0c2641':'3e6b83', 'b6dbef':'ffffff', 'b3e7ff':'fff9d4',
  'ffd9a1':'fff7db', 'fadbb0':'fffdf8', 'a5bac5':'f8f3e3', '6987a1':'dbe6ec',
  '446281':'b8ceda', '284362':'96b5ca', 'cb6959':'ee6655', '894957':'cd423b',
  '482e47':'ad413e', '964550':'d45542', 'ddd3ba':'fdf5dc', '72809a':'abbed2',
  '0c1d34':'ffffff', '0c1e36':'ffffff', '0d213b':'f5faff', '0c2039':'f1faff', '102740':'ecf7ff'
}
const day = source.replaceAll('class="night"', 'display="none"')
  .replace('class="day" display="none"', 'class="day"')
  .replace(/#([0-9a-f]{6})\b/g, (value, key) => daylight[key] ? '#'+daylight[key] : value)
writeFileSync(target+'harbor-day.png', new Resvg(day).render().asPng())
