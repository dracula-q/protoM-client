// node build-poses.mjs — export editable, transparent SVG key poses.
// All frames have a 160 unit canvas. The clip at the bottom is intentional for peek/emerge.
import {mkdirSync, writeFileSync} from "node:fs"
const names = ['idle','blink','up','down','look','lean','dash','brake','alert','annoyed','relax','peek','emerge','rise','spin','proud','wrap','rest','sleep','wake','drag','drop','offline','connect','float','hide','rush','dive','squint','yawn']
const path=(fill,d)=>'<path fill="'+fill+'" d="'+d+'"/>'
const group=(id,transform,content)=>'<g id="'+id+'" transform="'+transform+'">'+content+'</g>'
const svg=(w,h,content)=>'<svg xmlns="http://www.w3.org/2000/svg" width="'+w+'" height="'+h+'" viewBox="0 0 '+w+' '+h+'">'+content+'</svg>\n'
const ivory='#FFEFD3',shadow='#C3A385', deep='#795B48',ink='#30231B',light='#FFF9E9',rust='#B94C19',copper='#EC782C',dark='#672810'
function draw(n) {
  const match=(...ns)=>ns.includes(n)
  const lean=match('lean','annoyed','down','drag','dive')?8:match('up','proud','brake','rise','alert')?-14:match('look','wake')?-6:0
  const hips=match('dash','drag','drop','spin','float','rush','dive')
  const cover=match('wrap','sleep','rest','offline')
  let body=hips?
    path(deep,'M112 54 Q134 91 89 101 Q39 101 12 131 Q18 116 38 102 Q12 104 3 98 Q47 98 77 63Z')+
    path(ivory,'M110 57 Q136 89 86 98 Q46 99 16 127 Q29 103 85 81 Q56 99 15 98 Q63 88 78 68Z')+
    path(light,'M110 71 Q119 91 74 97 L41 107 Q86 78 110 71') :
    path(deep,'M80 53 L116 51 Q131 74 108 88 L88 102 L104 117 Q102 124 78 133 Q60 140 74 153 Q51 143 84 120 L64 107 Q54 98 68 86 L82 72Z')+
    path(shadow,'M77 67 L112 53 Q118 75 92 90 L64 104 Q58 93 77 82Z')+
    path(ivory,'M67 101 C75 86 111 79 114 54 Q129 74 104 89 L82 102 Q67 109 100 117 L78 132 Q61 142 73 152 Q53 143 89 120 Q59 114 67 101')+
    path(light,'M66 103 L104 86 Q124 73 117 64 Q120 81 96 87 L72 98Z')+
    path(shadow,'M84 101 L103 117 Q70 113 84 101M100 121 Q62 138 69 148 L75 137Z')
  let scarfTail=match('brake','wake')?
    path(dark,'M98 65 Q127 77 139 51 L155 59 Q132 98 96 71Z')+path(copper,'M98 63 Q124 76 139 49 L155 59 L142 56 Q130 82 96 68Z'):
    match('wrap','rest','sleep','offline')?
    path(rust,'M84 56 Q66 71 42 58 Q24 49 10 69 Q26 62 45 74 Q71 83 92 70Z')+path(copper,'M74 66 Q30 44 14 67 Q36 55 74 74Z'):
    path(dark,'M89 53 Q54 92 27 68 L48 72 L74 53Z')+
    path(rust,'M88 58 Q63 86 38 68 Q22 59 4 78 Q23 45 48 59 Q68 72 83 54Z')+
    path(copper,'M73 64 Q58 72 39 61 Q23 55 7 75 Q25 60 41 68 Q56 78 73 64Z')
  const head=path(deep,'M32 40 Q52 24 68 30 L97 12 L123 39 L112 60 L79 66 L55 49Z')+
    path(shadow,'M33 39 L66 31 L99 11 L86 43 L78 61 L55 48 L68 39Z')+
    path(ivory,'M32 40 Q45 28 62 30 Q80 30 95 11 Q82 18 67 17 L52 20 Q60 10 68 13 Q78 16 90 9 L100 8 L124 37 L110 57 L86 66 L71 53 L83 30 Q68 43 53 34 Q45 33 32 40Z')+
    path(deep,'M55 20 Q66 14 71 17 L90 13 L78 23 L64 20Z')+
    path(shadow,'M54 34 Q81 36 96 14 Q92 41 70 52 L60 47 L74 41Z')+
    path(light,'M97 10 L124 37 L116 39 L98 16 Q92 33 82 39Z')+
    path('#E6C6A7','M76 56 L91 61 L110 52 L114 46 L121 41 L112 58 L86 65Z')
  const eyes = match('blink','sleep','relax','hide','offline','yawn')?'M84 44 Q91 50 99 43 Q92 53 84 44 M108 42 Q113 46 118 39 Q115 49 108 42':
    match('alert','wake','brake')?'M90 42 Q97 38 97 46 Q96 51 90 48ZM110 40 Q116 35 116 43 Q114 49 110 45Z':
    match('annoyed','dash','lean','squint','rush')?'M84 40 L102 46 L93 49ZM109 44 L119 37 L115 44Z':
    match('look','up','down')?'M84 45 L102 39 L97 46 L91 47 L89 45ZM109 42 L119 41 L116 45 L111 45Z':
    'M82 46 L102 43 L99 45 L96 49 L91 49 L87 46ZM108 42 L120 39 L116 44 L111 45Z'
  const scarf=path(dark,'M69 56 L85 62 L112 51 Q123 48 117 61 L120 67 L85 79 L70 70Z')+
    path(rust,'M69 55 L86 61 Q108 50 118 52 L115 60 L84 72 L71 65ZM80 74 L117 60 L119 65 L95 73Z')+
    path(copper,'M76 64 Q106 50 117 52 L113 55 L83 66ZM73 66 L80 70 L91 68 L82 73Z')+
    path(dark,'M69 57 L85 61 L77 63Z')
  const wrap=path(dark,'M70 63 Q94 80 119 61 Q133 78 111 88 L68 102 L66 88 L77 81Z')+path(rust,'M70 66 Q88 82 121 63 Q125 79 103 84 L70 98 Q67 89 79 82 L69 75Z')+path(copper,'M73 70 Q92 85 120 68 Q108 81 81 82Z')
  let art=group('body','rotate('+(match('connect','spin')?18:match('rise')?-12:0)+' 91 65)',body)+
    group('scarf-tail','rotate('+(match('dash','proud','connect','rush')?14:match('down','offline','drag','yawn')?-16:0)+' 87 61)',scarfTail)+
    group('head','rotate('+lean+' 92 58)',head+group('eyes','translate('+(n==='look'?2:0)+' '+(n==='up'?-3:n==='down'?1:0)+')',path(ink,eyes)))+
    group('collar','translate(0 0)',scarf)
  if(cover)art+=group('scarf-wrap','translate(0 0)',wrap)
  if(n==='spin')art+=path(rust,'M34 69 Q8 87 65 93 Q149 102 128 53 Q161 90 101 105 Q-6 112 34 69Z')+path(copper,'M22 93 Q63 114 123 91 Q88 111 22 93Z')
  const offsets={peek:93,emerge:51,rise:2,dive:6,yawn:20,rest:84,sleep:84,hide:115,drop:14,offline:55,wrap:42,wake:26}
  const angle={drag:-12,rush:-18,dive:20,squint:-7,yawn:-8,alert:-5,drop:6,float:7,lean:6,proud:-5,connect:8,spin:11}
  return group('shoroh',(match('drop','drag','spin','rush','dive','float','wake','rise','connect')?'translate(9 5) scale(.92) ':'')+'translate(0 '+(offsets[n]||0)+') rotate('+(angle[n]||0)+' 88 72)',art)
}
mkdirSync(new URL('poses/',import.meta.url),{recursive:true})
let page=path('#0A0A0A','M0 0H1200V1120H0Z')
for(const [i,n] of names.entries()){
 const raw=svg(160,160,draw(n))
 writeFileSync(new URL('poses/'+n+'.svg',import.meta.url),raw)
 page+='<svg x="'+(i%6*200+20)+'" y="'+(Math.floor(i/6)*220+14)+'" width="160" height="160" overflow="hidden">'+draw(n).replaceAll('id="','id="'+n+'-')+'</svg><text font-family="monospace" font-size="16" fill="#EAE3D2" text-anchor="middle" x="'+(i%6*200+100)+'" y="'+(Math.floor(i/6)*220+202)+'">'+n+'</text>'
}
writeFileSync(new URL('poses.svg',import.meta.url),svg(1200,1120,page))
