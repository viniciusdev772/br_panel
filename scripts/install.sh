#!/bin/sh
# Instala (ou atualiza) o BR Panel como serviço systemd, compilando a partir do código-fonte.
#
#   curl -fsSL https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts/install.sh | sudo sh
#   ... | sudo sh -s -- --with-nginx          # também instala nginx e certbot (domínios e SSL)
#   ... | sudo sh -s -- --ref v0.13.0         # uma tag, branch ou commit em vez da main
#
# O script clona o repositório inteiro em /opt/brpanel/src, instala um Go oficial (conferido por
# SHA-256) só para o painel em /opt/brpanel/go, compila e instala /usr/local/bin/brpanel.
# Rodar de novo atualiza o código, recompila (o binário anterior fica em brpanel.bak) e preserva
# a unit e os dados.
set -eu

REPO_URL="https://github.com/viniciusdev772/br_panel.git"
MODULE="github.com/viniciusdev772/br_panel"
PREFIX=/opt/brpanel
SRC=$PREFIX/src
GOROOT_DIR=$PREFIX/go
BIN=/usr/local/bin/brpanel
UNIT=/etc/systemd/system/brpanel.service
REF=main
WITH_NGINX=0

die() { echo "erro: $*" >&2; exit 1; }
say() { echo "==> $*"; }

while [ $# -gt 0 ]; do
	case "$1" in
	--ref | --version) [ $# -ge 2 ] || die "$1 precisa de um valor (ex.: main ou v0.13.0)"; REF=$2; shift 2 ;;
	--with-nginx) WITH_NGINX=1; shift ;;
	-h | --help) sed -n '2,11p' "$0" 2>/dev/null || true; exit 0 ;;
	*) die "opção desconhecida: $1" ;;
	esac
done

# A referência vai para o git como argumento: só nomes comuns de branch, tag ou commit.
case "$REF" in
-* | *..* | *[!A-Za-z0-9._/-]*) die "referência inválida: $REF" ;;
esac

[ "$(uname -s)" = Linux ] || die "o BR Panel só roda em Linux"
[ "$(id -u)" -eq 0 ] || die "rode como root (ex.: sudo sh install.sh)"
command -v systemctl >/dev/null 2>&1 || die "systemd não encontrado: o painel gerencia as aplicações com systemd"

case "$(uname -m)" in
x86_64 | amd64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*) die "arquitetura não suportada: $(uname -m) (use amd64 ou arm64)" ;;
esac

APT_UPDATED=0
apt_install() {
	command -v apt-get >/dev/null 2>&1 || die "instale manualmente: $* (apt-get não encontrado)"
	if [ "$APT_UPDATED" -eq 0 ]; then
		DEBIAN_FRONTEND=noninteractive apt-get update -qq
		APT_UPDATED=1
	fi
	DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@"
}

command -v curl >/dev/null 2>&1 || { say "instalando curl"; apt_install curl ca-certificates; }
fetch() { curl -fsSL --retry 3 "$1" -o "$2"; }

command -v git >/dev/null 2>&1 || { say "instalando git (o painel clona os repositórios com ele)"; apt_install git; }
command -v tar >/dev/null 2>&1 || apt_install tar
if [ "$WITH_NGINX" -eq 1 ]; then
	say "instalando nginx e certbot"
	apt_install nginx certbot
fi

TMP=$(mktemp -d)
SWAP=""
cleanup() {
	if [ -n "$SWAP" ]; then
		swapoff "$SWAP" 2>/dev/null || true
		rm -f "$SWAP"
	fi
	rm -rf "$TMP"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

mkdir -p "$PREFIX"
chmod 0755 "$PREFIX"

# --- código-fonte: o repositório inteiro, com histórico e tags (a versão vem do git describe) ---
if [ -d "$SRC/.git" ]; then
	say "atualizando o código em $SRC"
	git -C "$SRC" remote set-url origin "$REPO_URL"
	git -C "$SRC" fetch --quiet --prune --tags --force origin '+refs/heads/*:refs/remotes/origin/*' ||
		die "não consegui baixar as mudanças de $REPO_URL"
else
	say "clonando $REPO_URL em $SRC"
	rm -rf "$SRC"
	git clone --quiet "$REPO_URL" "$SRC" || die "não consegui clonar $REPO_URL"
fi

# Uma branch anda com o remoto; tag e commit ficam fixos.
if git -C "$SRC" rev-parse --verify --quiet "refs/remotes/origin/$REF^{commit}" >/dev/null; then
	TARGET="origin/$REF"
elif git -C "$SRC" rev-parse --verify --quiet "$REF^{commit}" >/dev/null; then
	TARGET="$REF"
else
	die "não encontrei a branch, tag ou commit \"$REF\" em $REPO_URL"
fi
git -C "$SRC" checkout --quiet --force --detach "$TARGET"
git -C "$SRC" clean -qfdx
COMMIT=$(git -C "$SRC" rev-parse --short HEAD)
VERSION=$(git -C "$SRC" describe --tags --always 2>/dev/null || echo "$COMMIT")
say "código em $VERSION ($COMMIT)"

# --- Go: o mínimo vem do go.mod; usa o Go do painel se servir, senão instala o oficial ---
NEED=$(sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' "$SRC/go.mod" | head -n 1)
[ -n "$NEED" ] || die "não consegui ler a versão do Go em go.mod"

# version_ge A B: verdadeiro se A >= B (números separados por ponto).
version_ge() {
	a=$1
	b=$2
	while [ -n "$a$b" ]; do
		x=${a%%.*}
		y=${b%%.*}
		if [ "$x" = "$a" ]; then a=""; else a=${a#*.}; fi
		if [ "$y" = "$b" ]; then b=""; else b=${b#*.}; fi
		x=${x:-0}
		y=${y:-0}
		[ "$x" -gt "$y" ] && return 0
		[ "$x" -lt "$y" ] && return 1
	done
	return 0
}

HAVE=""
if [ -x "$GOROOT_DIR/bin/go" ]; then
	# Roda em /: um go.mod ou go.work na pasta de onde o script foi chamado não pode mudar a resposta.
	HAVE=$(cd / && GOTOOLCHAIN=local "$GOROOT_DIR/bin/go" env GOVERSION 2>/dev/null | sed 's/^go//; s/[^0-9.].*$//' || true)
fi
if [ -n "$HAVE" ] && version_ge "$HAVE" "$NEED"; then
	say "usando o Go $HAVE de $GOROOT_DIR"
else
	# Em dois passos: num pipe o código de saída é o do head, e uma falha do curl passaria batida.
	GOV=$(curl -fsSL --retry 3 'https://go.dev/VERSION?m=text') || die "não consegui consultar a versão atual do Go em go.dev"
	GOV=$(printf '%s\n' "$GOV" | head -n 1)
	case "$GOV" in go[0-9]*) ;; *) die "resposta inesperada de go.dev: $GOV" ;; esac
	version_ge "${GOV#go}" "$NEED" || die "o Go mais novo ($GOV) é mais antigo que o exigido pelo go.mod ($NEED)"
	TARBALL="$GOV.linux-$ARCH.tar.gz"
	say "baixando o Go oficial ($TARBALL)"
	fetch "https://dl.google.com/go/$TARBALL" "$TMP/$TARBALL" || die "não consegui baixar $TARBALL"
	# A soma esperada vem da lista oficial em go.dev, outro servidor que o do arquivo.
	fetch 'https://go.dev/dl/?mode=json' "$TMP/go.json" || die "não consegui baixar a lista de somas do Go"
	WANT=$(tr -d ' \n\r\t' <"$TMP/go.json" | sed -n "s/.*\"filename\":\"$TARBALL\"[^}]*\"sha256\":\"\([0-9a-f]\{64\}\)\".*/\1/p")
	[ ${#WANT} -eq 64 ] || die "não achei a soma SHA-256 de $TARBALL em go.dev"
	GOT=$(sha256sum "$TMP/$TARBALL" | cut -d' ' -f1)
	[ "$GOT" = "$WANT" ] || die "a soma SHA-256 de $TARBALL não confere; instalação cancelada"
	rm -rf "$GOROOT_DIR.new"
	mkdir -p "$GOROOT_DIR.new"
	tar -C "$GOROOT_DIR.new" --strip-components=1 -xzf "$TMP/$TARBALL" || die "não consegui extrair $TARBALL"
	rm -rf "$GOROOT_DIR"
	mv "$GOROOT_DIR.new" "$GOROOT_DIR"
	say "Go ${GOV#go} instalado em $GOROOT_DIR (só para o painel; outro Go do servidor fica como está)"
fi
GO=$GOROOT_DIR/bin/go

# --- memória: compilar o SQLite puro-Go pede ~1 GB; em máquina pequena, swap temporário ---
mem_kb() { sed -n "s/^$1: *\([0-9]*\) kB/\1/p" /proc/meminfo; }
FREE_KB=$(($(mem_kb MemAvailable) + $(mem_kb SwapFree)))
PARALLEL=""
if [ "$FREE_KB" -lt 1572864 ]; then
	PARALLEL="-p 1"
	SWAP=/var/tmp/brpanel-build.swap
	# Só cria o swap se o disco ficar com 1 GB de folga: sem espaço, o dd abaixo escreve até encher
	# o disco, que é o mesmo das aplicações e dos bancos do servidor.
	DISK_KB=$(df -Pk /var/tmp 2>/dev/null | tail -n 1 | tr -s ' ' | cut -d' ' -f4)
	if [ "${DISK_KB:-0}" -lt 3145728 ]; then
		say "pouca memória livre ($((FREE_KB / 1024)) MB) e pouco disco para swap temporário; compilando assim mesmo (pode faltar memória)"
		SWAP=""
	fi
fi
if [ -n "$SWAP" ]; then
	say "pouca memória livre ($((FREE_KB / 1024)) MB): criando 2 GB de swap temporário para compilar"
	if fallocate -l 2G "$SWAP" 2>/dev/null || dd if=/dev/zero of="$SWAP" bs=1M count=2048 2>/dev/null; then
		chmod 600 "$SWAP"
		if ! { mkswap "$SWAP" >/dev/null 2>&1 && swapon "$SWAP" 2>/dev/null; }; then
			say "não deu para ativar o swap; compilando assim mesmo (pode faltar memória)"
			rm -f "$SWAP"
			SWAP=""
		fi
	else
		rm -f "$SWAP"
		SWAP=""
	fi
fi

# --- compilação ---
say "compilando (de 1 a 5 minutos na primeira vez; as seguintes usam o cache)"
mkdir -p "$PREFIX/cache/go-build" "$PREFIX/cache/gomod" "$PREFIX/cache/gopath"
# PARALLEL fica sem aspas de propósito: é vazio ou "-p 1".
(
	cd "$SRC"
	env GOROOT="$GOROOT_DIR" GOPATH="$PREFIX/cache/gopath" GOCACHE="$PREFIX/cache/go-build" \
		GOMODCACHE="$PREFIX/cache/gomod" GOTOOLCHAIN=local GOFLAGS=-mod=readonly CGO_ENABLED=0 \
		"$GO" build $PARALLEL -trimpath -ldflags "-s -w -X $MODULE/internal/cli.Version=$VERSION" \
		-o "$TMP/brpanel" ./cmd/brpanel
) || die "a compilação falhou (veja as mensagens acima)"
[ -s "$TMP/brpanel" ] || die "a compilação não gerou o binário"

UPGRADE=0
if [ -x "$BIN" ]; then
	UPGRADE=1
	cp -p "$BIN" "$BIN.bak"
fi
install -m 0755 "$TMP/brpanel" "$BIN.new"
mv -f "$BIN.new" "$BIN"

# A unit só é criada na primeira vez: quem já a editou (ex.: -addr 127.0.0.1:8080 depois do SSL) não perde a mudança.
if [ ! -f "$UNIT" ]; then
	cat >"$UNIT" <<'EOF'
[Unit]
Description=BR Panel
After=network.target docker.service
Wants=docker.service

[Service]
ExecStart=/usr/local/bin/brpanel -data /var/lib/brpanel -addr :8080
Restart=on-failure
# Sem memória (um emulador usando tudo), o kernel derruba um contêiner antes do painel.
OOMScoreAdjust=-500
# O painel precisa de root para gerenciar units systemd e o Nginx.
# Na primeira execução, o token de instalação aparece em: journalctl -u brpanel

[Install]
WantedBy=multi-user.target
EOF
fi
systemctl daemon-reload

if [ "$UPGRADE" -eq 1 ] && systemctl is-active --quiet brpanel; then
	systemctl restart brpanel
	say "BR Panel atualizado para $VERSION e reiniciado (versão anterior em $BIN.bak)"
	exit 0
fi

systemctl enable --now brpanel >/dev/null 2>&1 || die "falha ao iniciar o serviço: veja journalctl -u brpanel"
say "BR Panel $VERSION instalado e em execução"

# No primeiro início o painel registra o link de configuração (com o código de instalação).
LINK=""
i=0
while [ $i -lt 20 ] && [ -z "$LINK" ]; do
	LINK=$(journalctl -u brpanel --no-pager -n 50 2>/dev/null | grep -o 'http://[^ ]*/setup/\{0,1\}?code=[^ ]*' | tail -n 1 || true)
	[ -n "$LINK" ] || {
		sleep 1
		i=$((i + 1))
	}
done

echo
if [ -n "$LINK" ]; then
	echo "Abra este link para criar seu usuário e senha:"
	echo "  $LINK"
else
	echo "Veja o link de configuração com:  journalctl -u brpanel | grep 'PRIMEIRO INÍCIO'"
fi
echo "O painel escuta na porta 8080: libere-a no firewall se necessário."
