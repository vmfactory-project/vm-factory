import os
import sys,subprocess
from playwright.sync_api import sync_playwright
subprocess.run(['python3','build.py',sys.argv[1]],check=True)
h=open('proc.html').read().replace('</style>','h2,h3{break-after:avoid}h3+pre,h3+table,h3+p,h2+p,h2+table{break-before:avoid}table,pre{break-inside:auto}tr,pre,blockquote{break-inside:avoid}img{max-width:100%;border:1px solid #c9c9c9;margin:8px 0;break-inside:avoid}</style>')
import re
h=re.sub(r'<table>(.*?)</table>',lambda m:('<table style="break-inside:avoid">' if m.group(1).count('<tr>')<7 else '<table>')+m.group(1)+'</table>',h,flags=re.S)
open('proc2.html','w').write(h)
with sync_playwright() as p:
    b=p.chromium.launch();pg=b.new_page();pg.goto('file://'+os.path.dirname(os.path.abspath(__file__))+'/proc2.html')
    pg.pdf(path='raw.pdf',format='A4',scale=float(sys.argv[2]),margin={'top':'15mm','bottom':'18mm','left':'14mm','right':'14mm'},print_background=True);b.close()
