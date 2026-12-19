import asyncio
import unittest

import httpx

from demo.wait_for_dependencies import check_http, check_tcp


class DependencyWaitTests(unittest.IsolatedAsyncioTestCase):
    async def test_check_tcp_accepts_a_listening_dependency(self):
        async def close_connection(_reader, writer):
            writer.close()
            await writer.wait_closed()

        server = await asyncio.start_server(close_connection, "127.0.0.1", 0)
        port = server.sockets[0].getsockname()[1]
        try:
            await check_tcp(f"127.0.0.1:{port}")
        finally:
            server.close()
            await server.wait_closed()

    async def test_check_tcp_rejects_malformed_target(self):
        with self.assertRaises(ValueError):
            await check_tcp("missing-port")

    async def test_check_http_rejects_unready_dependency(self):
        async def service_unavailable(_request):
            return httpx.Response(503)

        async with httpx.AsyncClient(
            transport=httpx.MockTransport(service_unavailable)
        ) as client:
            with self.assertRaises(httpx.HTTPStatusError):
                await check_http(client, "http://dependency/ready")


if __name__ == "__main__":
    unittest.main()
