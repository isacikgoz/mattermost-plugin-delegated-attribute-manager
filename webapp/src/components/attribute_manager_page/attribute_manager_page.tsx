// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useCallback, useEffect, useState} from 'react';
import {Link} from 'react-router-dom';

import AttributesTab from './attributes_tab';
import UsersTab from './users_tab';
import './attribute_manager_page.scss';

import {api} from '../../api/client';
import type {AttributeResponse, MeResponse} from '../../api/client';

type LoadState = 'loading' | 'authorized' | 'unauthorized' | 'error';

type TabKey = 'attributes' | 'users';

const AttributeManagerPage: React.FC = () => {
    const [state, setState] = useState<LoadState>('loading');
    const [me, setMe] = useState<MeResponse | null>(null);
    const [attributes, setAttributes] = useState<AttributeResponse[]>([]);
    const [error, setError] = useState<string | null>(null);
    const [activeTab, setActiveTab] = useState<TabKey>('attributes');

    const loadAttributes = useCallback(async () => {
        const list = await api.listAttributes();
        setAttributes(list);
    }, []);

    const refresh = useCallback(async () => {
        try {
            setError(null);
            const meResp = await api.me();
            setMe(meResp);
            if (!meResp.is_owner && !meResp.is_delegate) {
                setState('unauthorized');
                return;
            }
            await loadAttributes();
            setState('authorized');
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
            setState('error');
        }
    }, [loadAttributes]);

    useEffect(() => {
        refresh();
    }, [refresh]);

    // The page gets re-mounted when product registration toggles, so
    // owner/delegate changes that affect access show up automatically.
    // Within-page actions call refresh() directly after each mutation,
    // so we don't need additional websocket plumbing here.

    if (state === 'loading') {
        return (
            <div className='AttributeManagerPage AttributeManagerPage--centered'>
                <div className='AttributeManagerPage__placeholder'>{'Loading…'}</div>
            </div>
        );
    }

    if (state === 'error') {
        return (
            <div className='AttributeManagerPage AttributeManagerPage--centered'>
                <div className='AttributeManagerPage__error'>
                    <h2>{'Something went wrong'}</h2>
                    <p>{error}</p>
                    <button
                        type='button'
                        className='AttributeManagerPage__button'
                        onClick={refresh}
                    >
                        {'Retry'}
                    </button>
                </div>
            </div>
        );
    }

    if (state === 'unauthorized' || !me) {
        return (
            <div className='AttributeManagerPage AttributeManagerPage--centered'>
                <div className='AttributeManagerPage__notice'>
                    <h2>{'Access restricted'}</h2>
                    <p>
                        {'You are not currently registered as an attribute owner or delegate. ' +
                            'Ask a system admin to add you in System Console → Plugins → Delegated Attribute Manager, ' +
                            'or ask an attribute owner to delegate one of their attributes to you.'}
                    </p>
                </div>
            </div>
        );
    }

    return (
        <div className='AttributeManagerPage'>
            <header className='AttributeManagerPage__header'>
                <Link
                    to='/'
                    className='AttributeManagerPage__back-link'
                >
                    <i className='icon icon-arrow-left'/>
                    {'Back to Channels'}
                </Link>
                <h1>{'Delegated Attribute Manager'}</h1>
                <p className='AttributeManagerPage__subtitle'>
                    {me.is_owner ?
                        'Manage the Custom Profile Attributes you own and assign their values to users.' :
                        'Assign values for attributes that have been delegated to you.'}
                </p>
                <nav className='AttributeManagerPage__tabs'>
                    <button
                        type='button'
                        className={`AttributeManagerPage__tab ${activeTab === 'attributes' ? 'is-active' : ''}`}
                        onClick={() => setActiveTab('attributes')}
                    >
                        {'Attributes'}
                    </button>
                    <button
                        type='button'
                        className={`AttributeManagerPage__tab ${activeTab === 'users' ? 'is-active' : ''}`}
                        onClick={() => setActiveTab('users')}
                    >
                        {'Users'}
                    </button>
                </nav>
            </header>

            <main className='AttributeManagerPage__body'>
                {activeTab === 'attributes' && (
                    <AttributesTab
                        me={me}
                        attributes={attributes}
                        refreshAttributes={loadAttributes}
                    />
                )}
                {activeTab === 'users' && (
                    <UsersTab attributes={attributes}/>
                )}
            </main>
        </div>
    );
};

export default AttributeManagerPage;
