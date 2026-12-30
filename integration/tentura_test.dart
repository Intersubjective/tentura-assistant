@Tags(['pg'])
library;

import 'dart:io';

import 'package:test/test.dart';

import 'package:tentura_server/app/di.dart';
import 'package:tentura_server/domain/port/remote_storage_port.dart';

import '../../tentura/packages/server/test/support/room_message_storage_fixture.dart';

import '../../tentura/packages/server/test/agent/authorize/oauth_authorize_pg_fixture.dart';
import '../../tentura/packages/server/test/agent/token/oauth_token_pg_fixture.dart';
import '../../tentura/packages/server/test/agent/mcp/mcp_pg_fixture.dart';
import '../../tentura/packages/server/test/agent/conformance/mcp_peer_fixture.dart';

Future<void> main() => McpPgFixture.register(
  'assistant_go',
  (fixture) {
    test(
      'Go public client exchanges, refreshes, reads, publishes, attaches photos, reads the cover and revokes',
      () async {
        final h = fixture();
        final peer = await McpPeerFixture.start(h, production: true);
        final code = await h.oauth.approveCode(
          scopes: ['tentura.read', 'requests.write'],
        );
        final result = await Process.run(
          Platform.environment['GO_PEER']!,
          [r'-test.run=^TestTenturaPeer$', '-test.v'],
          environment: {
            'PEER_ENDPOINT': peer.endpoint.origin,
            'PEER_ID': h.oauth.clientId,
            'PEER_REDIRECT': authorizeRedirect,
            'PEER_CODE': code,
          },
        );
        print(result.stdout);
        expect(result.exitCode, 0, reason: '${result.stderr}');
      },
    );
  },
  connections: 3,
  beforeStart: () async {
    getIt
      ..skipDoubleRegistration = true
      ..registerSingleton<RemoteStoragePort>(RoomMediaMemoryStorage());
    addTearDown(() {
      getIt.skipDoubleRegistration = false;
    });
  },
);
