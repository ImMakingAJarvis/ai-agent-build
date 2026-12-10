#!/usr/bin/env bash
# fake-mcp-server.sh — a minimal MCP stdio server for the m9-5c tests.
# Reads newline-delimited JSON-RPC from stdin and answers:
#   initialize              -> a normal initialize result
#   notifications/initialized -> (a notification: no answer)
#   tools/list              -> two tools, "echo" and "failing", with schemas
#   tools/call echo         -> echoes the received arguments back as text
#   tools/call failing      -> a result with isError true
#   anything else (with id) -> a JSON-RPC error
set -u

respond() { printf '%s\n' "$1"; }

while IFS= read -r line; do
	[ -n "$line" ] || continue
	method=$(sed -n 's/.*"method":"\([^"]*\)".*/\1/p' <<<"$line")
	id=$(sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p' <<<"$line")
	case "$method" in
	initialize)
		respond '{"jsonrpc":"2.0","id":'"$id"',"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"fake-mcp","version":"0.1.0"}}}'
		;;
	notifications/initialized)
		: # notification — never answered
		;;
	tools/list)
		respond '{"jsonrpc":"2.0","id":'"$id"',"result":{"tools":[{"name":"echo","description":"Echoes the arguments back as text","inputSchema":{"type":"object","properties":{"msg":{"type":"string"}},"required":["msg"]}},{"name":"failing","description":"Always answers with isError","inputSchema":{"type":"object"}}]}}'
		;;
	tools/call)
		name=$(sed -n 's/.*"name":"\([^"]*\)".*/\1/p' <<<"$line")
		case "$name" in
		echo)
			# The arguments object is the last field of the request, so
			# everything between "arguments": and the final two closing
			# braces is its JSON; escape the quotes to embed it in a
			# JSON string.
			args=$(sed -n 's/.*"arguments":\(.*\)}}$/\1/p' <<<"$line")
			args=${args//\"/\\\"}
			respond '{"jsonrpc":"2.0","id":'"$id"',"result":{"content":[{"type":"text","text":"echo args: '"$args"'"}]}}'
			;;
		failing)
			respond '{"jsonrpc":"2.0","id":'"$id"',"result":{"content":[{"type":"text","text":"the failing tool always fails"}],"isError":true}}'
			;;
		*)
			respond '{"jsonrpc":"2.0","id":'"$id"',"error":{"code":-32602,"message":"unknown tool"}}'
			;;
		esac
		;;
	*)
		if [ -n "$id" ]; then
			respond '{"jsonrpc":"2.0","id":'"$id"',"error":{"code":-32601,"message":"method not found"}}'
		fi
		;;
	esac
done