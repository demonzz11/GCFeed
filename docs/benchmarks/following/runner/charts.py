"""Draw static SVG charts from the pooled measurements."""
import csv
import math
from pathlib import Path
from html import escape

data = {(int(r['Size']), r['Mode'], r['Name'], r['Version']): r
        for r in csv.DictReader(open('summary.csv')) if r['Clients'] == '8'}
small, large = sorted({k[0] for k in data})
navy, grey, teal, gold = '#152b44', '#52677a', '#007967', '#ae4a06'

def start(h,title,sub):
    global svg
    svg = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1000 {h}" width="1000" height="{h}" font-family="sans-serif">',
           f'<title>{escape(title)}</title>', '<rect width="100%" height="100%" fill="white" rx="12"/>']
    text(32,40,title,23,navy,'start',700)
    text(32,69,sub,15,grey)

def text(x,y,s,sz=15,color=navy,align='start',weight=400):
    svg.append(f'<text x="{x}" y="{y}" font-size="{sz}" fill="{color}" text-anchor="{align}" font-weight="{weight}">{escape(str(s))}</text>')

def line(x,y,x2,y2,c='#dce5eb',w=1):
    svg.append(f'<line x1="{x}" x2="{x2}" y1="{y}" y2="{y2}" stroke="{c}" stroke-width="{w}"/>')

def save(name):
    Path(name+'.svg').write_text('\n'.join(svg+['</svg>'])+'\n')

start(435, '混合请求 · 8 并发', '各场景等权，三轮合并。每组 1,536 次请求。横条自零起算，同一列使用相同比例。')
text(32,109,'视频量 / 索引',15,grey)
text(245,109,'吞吐量  RPS ↑',16,navy,'start',700)
text(635,109,'P95  毫秒 ↓',16,navy,'start',700)
maxima = {key:max(float(r[key]) for k,r in data.items() if k[1]!='down' and k[2]=='mixed' and k[3]!='A') for key in ('RPS','P95_ms')}
for i,(n,mode) in enumerate([(small,'normal'),(small,'partial'),(large,'normal'),(large,'partial')]):
    y=145+i*72
    line(30,y-22,968,y-22)
    text(32,y+16,f'{n:,}',16,navy,'start',600)
    text(116,y+16,'正常' if mode=='normal' else '缺失',14,grey)
    for j,(v,color) in enumerate([('B',teal),('C',gold)]):
        row=data[n,mode,'mixed',v]
        yy=y+24*j
        text(209,yy+4,v,15,color,'start',700)
        for x,key in [(245,'RPS'),(635,'P95_ms')]:
            value=float(row[key]);w=252*value/maxima[key]
            line(x,yy-2,x+w,yy-2,color,11)
            text(x+w+9,yy+3,f'{value:,.1f}',14,color,'start',600)
text(32,419,'B  Redis 候选与 MySQL 校验',15,teal,'start',600)
text(357,419,'C  MySQL 直接查页，两组共用卡片和计数缓存',15,gold,'start',600)
save('mixed')
start(490,'不同关注关系下，B 相对 C 的吞吐倍率',f'{large:,} 条视频 · 正常索引 · 8 并发。对数横轴每格翻倍，竖线 1× 表示持平。')
names={'ordinary':'普通用户','wide':'关注 800 人','multi':'12 个大 V','sparse':'仅关注 2 人','hot':'热点作者','deep':'深分页','overflow':'36 个大 V','stale':'过期候选'}
ratios={k:float(data[large,'normal',k,'B']['RPS'])/float(data[large,'normal',k,'C']['RPS']) for k in names}
lo=min(-1,math.floor(math.log2(min(ratios.values()))));hi=max(1,math.ceil(math.log2(max(ratios.values()))))
def xpos(i):return 210+(i-lo)*624/(hi-lo)
for i in range(lo,hi+1):
    x=xpos(i)
    text(x,107,f'{2**i:g}×',14,grey,'middle')
    line(x,118,x,435,grey if not i else '#dce5eb',2 if not i else 1)
for i,(k,label) in enumerate(names.items()):
    value=ratios[k];color=teal if value>=1 else gold
    y=140+i*39
    text(32,y+5,label,16)
    x=xpos(math.log2(value))
    line(xpos(0),y,x,y,color,5)
    svg.append(f'<circle cx="{x}" cy="{y}" r="7" fill="{color}"/>')
    text(952,y+5,f'{value:.2f}×',16,color,'end',600)
text(32,468,'左侧  C 吞吐更高',15,gold,'start',600)
text(359,468,'右侧  B 吞吐更高',15,teal,'start',600)
text(953,468,'接近 1× 的小差异不作稳定收益解读',14,grey,'end')
save('profiles')
