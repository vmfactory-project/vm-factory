import sys,io
from pypdf import PdfReader,PdfWriter
from reportlab.pdfgen import canvas
src,dst,label=sys.argv[1:4]
r=PdfReader(src);n=len(r.pages);w=PdfWriter()
for i,p in enumerate(r.pages):
    if i>0:
        W=float(p.mediabox.width);b=io.BytesIO();c=canvas.Canvas(b,pagesize=(W,float(p.mediabox.height)))
        c.setFont('Helvetica',8);c.setFillColorRGB(.4,.4,.4)
        c.drawCentredString(W/2,22,f'{label} - page {i+1} / {n}');c.save();b.seek(0)
        p.merge_page(PdfReader(b).pages[0])
    w.add_page(p)
w.write(dst);print(n)
