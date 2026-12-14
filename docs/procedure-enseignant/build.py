import re,markdown,sys
D='#1e293b'; T='#2563eb'
md=open('content.md').read()
parts=re.split(r'(?m)^## ',md)[1:]
BRK=set(sys.argv[1].split('|')) if len(sys.argv)>1 else set()
out=[]
for p in parts:
    title,body=p.split('\n',1)
    h=markdown.markdown(body,extensions=['tables','fenced_code','sane_lists']).replace('\\|','|')
    
    cls=' brk' if title in BRK else ''
    out.append(f'<div class="sec{cls}"><h2>{title}</h2>{h}</div>')
css=f'''
body{{font-family:"DejaVu Sans",Arial,sans-serif;color:{D};font-size:10.5pt;line-height:1.5}}
.cover{{text-align:center;padding-top:120px;page-break-after:always}}
.cover img{{width:360px}}
.cover .bar{{height:6px;background:{T};width:120px;margin:40px auto}}
.cover h1{{font-size:26pt;color:{D};margin:0 60px 14px}}
.cover p{{color:{T};font-size:13pt;margin:4px}}
.cover .small{{color:#8a8080;font-size:10pt;margin-top:60px}}
.cover .authors{{margin-top:8px}} .cover .authors a{{color:{T};text-decoration:none;font-weight:600}}
h2{{color:#fff;background:{D};padding:9px 14px;border-left:10px solid {T};font-size:15pt;margin:28px 0 12px;page-break-after:avoid}}
h3{{color:{T};font-size:12pt;margin:16px 0 4px;page-break-after:avoid}}
.brk{{page-break-before:always}}
pre{{background:#f1f1f1;border-left:4px solid {T};padding:8px 10px;font-family:"DejaVu Sans Mono",monospace;font-size:8.8pt;white-space:pre-wrap;word-wrap:break-word;color:{D};page-break-inside:avoid}}
blockquote{{margin:10px 0;padding:9px 12px;border-left:6px solid {T};background:#eff6ff;page-break-inside:avoid}}
blockquote p{{margin:0}}
li{{margin:2px 0}}
pre code{{background:none;padding:0}}
code{{background:#eff6ff;color:{D};font-family:"DejaVu Sans Mono",monospace;font-size:9pt;padding:0 3px}}
table{{border-collapse:collapse;width:100%;margin:8px 0;font-size:9.5pt}}
tr{{page-break-inside:avoid}}
p,li,h4{{page-break-inside:avoid;orphans:3;widows:3}}
table{{page-break-inside:auto}}
thead{{display:table-header-group}}
th{{background:{T};color:#fff;text-align:left;padding:6px 8px}}
td{{border-bottom:1px solid #d9d9d9;padding:6px 8px;vertical-align:top}}
tr:nth-child(even) td{{background:#f8fafc}}
'''
cover='<div class="cover"><img src="logo.png"><div class="bar"></div><h1>Maintenir VM Factory : images, logiciels et serveur</h1><p>Procédure de maintenance pour l’enseignant : images, scripts de la partie 4, mise à jour du serveur</p><p class="small">VM Factory 1.0 — version du 30 novembre 2026</p><p class="small authors">Réalisé par <a href="https://julien-chatillon.com">Julien CHATILLON</a> et <a href="https://francois-ferment.fr">François FERMENT</a></p></div>'
open('proc.html','w').write(f'<html><head><meta charset="utf-8"><style>{css}</style></head><body>{cover}{"".join(out)}</body></html>')
