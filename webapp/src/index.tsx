// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import manifest from 'manifest';
import type {Store, Action} from 'redux';

import type {GlobalState} from '@mattermost/types/store';

import type {PluginRegistry} from 'types/mattermost-webapp';

import AttributeOwnersSetting from './components/attribute_owners_setting/attribute_owners_setting';

export default class Plugin {
    // eslint-disable-next-line @typescript-eslint/no-unused-vars
    public async initialize(registry: PluginRegistry, _store: Store<GlobalState, Action<Record<string, unknown>>>) {
        // The setting key matches `AttributeOwners` declared in plugin.json's
        // settings_schema. Mattermost renders this React component in place of
        // the default form widget; persistence is handled by the plugin's REST
        // API which writes through to the KV store.
        // @see https://developers.mattermost.com/integrate/reference/webapp/webapp-reference/
        registry.registerAdminConsoleCustomSetting(
            'AttributeOwners',
            AttributeOwnersSetting,
            {showTitle: true},
        );
    }
}

declare global {
    interface Window {
        registerPlugin(pluginId: string, plugin: Plugin): void;
    }
}

window.registerPlugin(manifest.id, new Plugin());
