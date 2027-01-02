"""Renews siteEdges in engine/cloudflare.go: the Cloudflare addresses of well-known sites.

python3 build/edges.py [name server] [network card]     card: on a Mac, to ask past a VPN that is on

A line that is cut off from the world still lets some addresses through, and most often those of sites that people there cannot do
without. Measured on 2027-01-02 on Pishgaman: 10 of 139 such addresses were open, and 12 of 500 drawn at random.
"""
import concurrent.futures as cf
import ipaddress
import os
import re
import socket
import struct
import sys

SITES = """
registry.npmjs.org registry.yarnpkg.com www.npmjs.com unpkg.com cdnjs.cloudflare.com nodejs.org packagist.org laravel.com cdn.tailwindcss.com maxcdn.bootstrapcdn.com
use.fontawesome.com kit.fontawesome.com hub.docker.com auth.docker.io production.cloudflare.docker.com gitlab.com registry.gitlab.com stackoverflow.com superuser.com askubuntu.com
i.sstatic.net www.w3.org www.postgresql.org sourceforge.net downloads.sourceforge.net www.jenkins.io www.sonatype.com www.keycdn.com get.pnpm.io deno.land bun.sh vitejs.dev
www.cloudflare.com dash.cloudflare.com developers.cloudflare.com challenges.cloudflare.com static.cloudflareinsights.com ajax.cloudflare.com www.digitalocean.com cloud.digitalocean.com
www.namecheap.com cpanel.net www.hostinger.com www.cloudways.com www.vultr.com my.vultr.com www.contabo.com www.hugedomains.com plesk.com www.litespeedtech.com directadmin.com
chatgpt.com openai.com auth.openai.com cdn.oaistatic.com claude.ai www.anthropic.com www.perplexity.ai character.ai www.midjourney.com elevenlabs.io
discord.com cdn.discordapp.com media.discordapp.net gateway.discord.gg www.zoho.com www.notion.so www.canva.com static.canva.com miro.com www.figma.com trello.com www.grammarly.com
www.udemy.com www.researchgate.net www.sciencedirect.com www.elsevier.com www.scopus.com www.mendeley.com www.mdpi.com www.cambridge.org dictionary.cambridge.org www.wiley.com
onlinelibrary.wiley.com academic.oup.com www.tandfonline.com journals.sagepub.com moodle.org www.coursera.org www.overleaf.com www.turnitin.com www.semanticscholar.org www.jstor.org
www.coinbase.com www.kraken.com www.blockchain.com etherscan.io www.coingecko.com api.coingecko.com www.kucoin.com www.okx.com www.bybit.com www.tradingview.com www.investing.com
www.shopify.com cdn.shopify.com www.hubspot.com js.hs-scripts.com www.zendesk.com www.okta.com www.onetrust.com cdn.cookielaw.org www.semrush.com ahrefs.com elementor.com yoast.com
themeforest.net www.envato.com www.freepik.com www.flaticon.com www.pexels.com unsplash.com www.shutterstock.com www.fiverr.com www.upwork.com www.freelancer.com www.indeed.com
www.glassdoor.com www.crunchbase.com www.patreon.com medium.com www.quora.com www.mediafire.com www.4shared.com anydesk.com www.teamviewer.com www.malwarebytes.com www.avast.com
steamdb.info www.nexusmods.com www.curseforge.com www.epicgames.com www.roblox.com www.ea.com www.faceit.com www.transfermarkt.com www.sofascore.com www.flashscore.com
www.ikea.com www.adidas.com www.hm.com www.lg.com www.canon.com www.tp-link.com www.mikrotik.com www.ui.com www.zyxel.com www.dlink.com www.hikvision.com
www.marinetraffic.com www.flightradar24.com www.timeanddate.com www.accuweather.com www.speedtest.net www.who.int www.webmd.com www.drugs.com www.medscape.com www.uptodate.com
""".split()


def ask(server, card, name):
    for _ in range(3):
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        if card:
            s.setsockopt(socket.IPPROTO_IP, 25, socket.if_nametoindex(card))  # IP_BOUND_IF
        s.settimeout(3)
        number = os.urandom(2)
        try:
            s.sendto(number + b'\1\0\0\1\0\0\0\0\0\0' + b''.join(bytes([len(x)]) + x.encode() for x in name.split('.')) + b'\0\0\1\0\1', (server, 53))
            b = s.recv(4096)
        except OSError:
            continue
        finally:
            s.close()
        i, out = 12, []
        while b[i]:
            i += b[i] + 1
        i += 5
        for _ in range(struct.unpack('>H', b[6:8])[0]):
            while b[i] and b[i] < 0xC0:
                i += b[i] + 1
            i += 2 if b[i] >= 0xC0 else 1
            kind, _, _, n = struct.unpack('>HHIH', b[i:i + 10])
            i += 10
            if kind == 1:
                out.append(socket.inet_ntoa(b[i:i + n]))
            i += n
        return out
    return []


def main():
    server, card = (sys.argv[1:] + ['1.1.1.1', ''][len(sys.argv) - 1:])[:2]
    file = os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'engine', 'cloudflare.go')
    text = open(file).read()
    block = re.search(r'var scanRanges = prefixes\((.*?)\)\n', text, re.S)[1]
    ranges = [ipaddress.ip_network(x) for x in re.findall(r'[\d.]+/\d+', block)]
    with cf.ThreadPoolExecutor(24) as pool:
        found = dict(zip(SITES, pool.map(lambda n: ask(server, card, n), SITES)))
    mine = {n: [a for a in v if any(ipaddress.ip_address(a) in r for r in ranges)] for n, v in found.items()}
    edges = sorted({a for v in mine.values() for a in v}, key=lambda a: [int(x) for x in a.split('.')])
    if len(edges) < 150:
        sys.exit(f'only {len(edges)} addresses: this line or this name server cannot be trusted with it')
    lines, line = [], ''
    for a in edges:
        if len(line) + len(a) > 130:
            lines, line = lines + [line], ''
        line += a + ' '
    lines.append(line.rstrip())
    new = 'var siteEdges = strings.Fields("' + '" +\n\t"'.join(lines) + '")\n'
    text, n = re.subn(r'var siteEdges = strings\.Fields\(.*?"\)\n', lambda _: new, text, flags=re.S)
    if n != 1:
        sys.exit('siteEdges is not in engine/cloudflare.go')
    open(file, 'w').write(text)
    print(f'{len(edges)} addresses of {sum(bool(v) for v in mine.values())} sites; {sum(not v for v in found.values())} names gave none, the others are not at Cloudflare')


main()
