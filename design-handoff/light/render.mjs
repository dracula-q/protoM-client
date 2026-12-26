// Build light design references only. The client must use semantic tokens at runtime.
// node design-handoff/light/render.mjs    (Node + rsvg-convert + fontconfig)
import {readFileSync, writeFileSync, readdirSync, mkdirSync, mkdtempSync, rmSync} from 'node:fs'
import {fileURLToPath} from 'node:url'
import {tmpdir} from 'node:os'
import {join, resolve} from 'node:path'
import {execFileSync} from 'node:child_process'
process.chdir(fileURLToPath(new URL('.',import.meta.url)))
const read = f => readFileSync(f,'utf8')
const light = JSON.parse(read('palette.json')).color
const dark = {...JSON.parse(read('../ui/tokens.json')).color, activeTop:'#30302F', activeBottom:'#212120',
  btnTop:'#222',btnBottom:'#151515',contourDeep:'#30271F'}
const paint = new Map(Object.entries(dark).map(([name,value])=>[value,light[name]]))
function palette(source) {
  return source.replace(/<(path|text|rect|stop) [^>]+>/g,(tag,kind,at,full)=>{
    const label = kind === 'text' ? full.slice(at+tag.length).split('<')[0] : ''
    return tag.replace(/#[A-F0-9]{6}|#222\b/g,hex=>{
      if (hex === dark.bg && !tag.includes('width="1440"') && !tag.includes('width="412"') && !tag.includes('width="1200"')) return light.inkOnAccent
      if (hex === dark.accent && (label.includes('84,6') || tag.includes('stroke-width="1.65"') ||
          tag.includes('M12 3V21M5 14') || tag.includes('width="6" height="6"'))) return light.rx
      if (hex === dark.accent && tag.includes('M12 21V3M5 10')) return light.tx
      if (hex === dark.strong && tag.includes('stroke-width="1"') && kind === 'path') return light.grid
      if (hex === dark.accent && tag.includes('stroke-width="2"')) return light.focus
      if (hex === dark.text && tag.includes('width="18" height="18" rx="9"')) return light.inkOnAccent
      return paint.get(hex) ?? hex
    })
  }).replaceAll('<g id="shoroh"', '<g stroke="'+light.spriteOutline+'" stroke-width=".62" stroke-linejoin="round" id="shoroh"')
}
const temp = mkdtempSync(join(tmpdir(),'protom-layout-'))
const fontConf = join(temp,'fonts.conf')
const fonts = resolve('../../internal/gui/fonts').replaceAll('&','&amp;').replaceAll('<','&lt;')
writeFileSync(fontConf,'<fontconfig><include>/etc/fonts/fonts.conf</include><dir>'+fonts+'</dir><cachedir>'+temp+'</cachedir></fontconfig>')
function emit(src,dst,png){
  writeFileSync(dst,palette(read(src)))
  if(png) execFileSync('rsvg-convert',[dst,'-o',dst.replace(/\.svg$/,'.png')],{stdio:'inherit',env:{...process.env,FONTCONFIG_FILE:fontConf}})
}
try {
  for(const [src,dst] of [['../layout','layout'],['../ui/controls','controls']]){
    mkdirSync(dst,{recursive:true})
    for(const name of readdirSync(src).filter(n=>n.endsWith('.svg'))) emit(join(src,name),join(dst,name),dst==='layout')
  }
  emit('../ui/catalog.svg','catalog.svg',true)
  emit('../ui/topography.svg','topography.svg',false)
} finally {rmSync(temp,{recursive:true,force:true})}
