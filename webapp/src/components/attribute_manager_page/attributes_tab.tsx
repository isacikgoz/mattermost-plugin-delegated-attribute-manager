// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useCallback, useEffect, useMemo, useState} from 'react';

import UserPicker from './user_picker';

import type {AttributeOption, AttributeType, AttributeView, MeResponse} from '../../api/client';
import {api, userDisplayName} from '../../api/client';

type Props = {
    me: MeResponse;
    attributes: AttributeView[];
    refreshAttributes: () => Promise<void>;
};

const TYPE_OPTIONS: Array<{value: AttributeType; label: string}> = [
    {value: 'text', label: 'Text'},
    {value: 'select', label: 'Select (single)'},
    {value: 'multiselect', label: 'Multi-select'},
    {value: 'date', label: 'Date'},
    {value: 'user', label: 'User'},
    {value: 'multiuser', label: 'Multiple users'},
];

const ACCESS_MODE_OPTIONS = [
    {value: '', label: 'Public — visible to everyone'},
    {value: 'shared_only', label: 'Shared only — values visible only when shared (multi-select only)'},
    {value: 'source_only', label: 'Source only — only this plugin can read values'},
];

// AttributesTab is the per-attribute management view for the Attribute
// Manager workspace. Owners see a "Create attribute" button and edit
// controls; delegates see read-only metadata for attributes they have
// been granted assignment rights on.
const AttributesTab: React.FC<Props> = ({me, attributes, refreshAttributes}) => {
    const [selectedFieldID, setSelectedFieldID] = useState<string | null>(null);
    const [creating, setCreating] = useState(false);

    const selected = useMemo(
        () => attributes.find((a) => a.field_id === selectedFieldID) ?? null,
        [attributes, selectedFieldID],
    );

    useEffect(() => {
        if (selectedFieldID && !selected) {
            setSelectedFieldID(null);
        }
    }, [selected, selectedFieldID]);

    return (
        <div className='AttrTab'>
            <aside className='AttrTab__sidebar'>
                <div className='AttrTab__sidebar-header'>
                    <h3>{'Attributes'}</h3>
                    {me.can_create_attributes && (
                        <button
                            type='button'
                            className='AttrTab__primary-button'
                            onClick={() => {
                                setCreating(true);
                                setSelectedFieldID(null);
                            }}
                        >
                            {'+ Add attribute'}
                        </button>
                    )}
                </div>
                <ul className='AttrTab__list'>
                    {attributes.length === 0 && (
                        <li className='AttrTab__placeholder'>
                            {me.can_create_attributes ?
                                'You have not created any attributes yet.' :
                                'No attributes have been delegated to you.'}
                        </li>
                    )}
                    {attributes.map((attr) => (
                        <li
                            key={attr.field_id}
                        >
                            <button
                                type='button'
                                className={`AttrTab__list-item ${selected?.field_id === attr.field_id ? 'is-active' : ''}`}
                                onClick={() => {
                                    setSelectedFieldID(attr.field_id);
                                    setCreating(false);
                                }}
                            >
                                <span className='AttrTab__list-name'>{attr.name}</span>
                                <span className='AttrTab__list-meta'>
                                    {labelForType(attr.type)}
                                    <RoleBadge role={attr.caller_role}/>
                                </span>
                            </button>
                        </li>
                    ))}
                </ul>
            </aside>

            <section className='AttrTab__detail'>
                {creating && (
                    <CreateAttributeForm
                        onCancel={() => setCreating(false)}
                        onCreated={async (attr) => {
                            setCreating(false);
                            await refreshAttributes();
                            setSelectedFieldID(attr.field_id);
                        }}
                    />
                )}
                {!creating && selected && (
                    <AttributeDetail
                        key={selected.field_id}
                        attribute={selected}
                        refreshAttributes={refreshAttributes}
                        onDeleted={async () => {
                            setSelectedFieldID(null);
                            await refreshAttributes();
                        }}
                    />
                )}
                {!creating && !selected && (
                    <div className='AttrTab__empty'>
                        <h2>{'Select an attribute'}</h2>
                        <p>
                            {me.can_create_attributes ?
                                'Pick an attribute on the left to edit its schema or manage delegates, or create a new one.' :
                                'Pick a delegated attribute on the left to see its metadata. Owners control schema changes; you can assign values to users from the Users tab.'}
                        </p>
                    </div>
                )}
            </section>
        </div>
    );
};

const RoleBadge: React.FC<{role: AttributeView['caller_role']}> = ({role}) => {
    if (!role) {
        return null;
    }
    const className = role === 'owner' ? 'RoleBadge RoleBadge--owner' : 'RoleBadge RoleBadge--delegate';
    return <span className={className}>{role === 'owner' ? 'Owner' : 'Delegate'}</span>;
};

function labelForType(type: AttributeType): string {
    return TYPE_OPTIONS.find((o) => o.value === type)?.label ?? type;
}

const CreateAttributeForm: React.FC<{
    onCancel: () => void;
    onCreated: (attr: AttributeView) => Promise<void>;
}> = ({onCancel, onCreated}) => {
    const [name, setName] = useState('');
    const [type, setType] = useState<AttributeType>('text');
    const [accessMode, setAccessMode] = useState('');
    const [optionInput, setOptionInput] = useState('');
    const [options, setOptions] = useState<string[]>([]);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const showOptions = type === 'select' || type === 'multiselect';
    const allowSharedOnly = type === 'select' || type === 'multiselect';

    const submit = useCallback(async () => {
        try {
            setError(null);
            setBusy(true);
            if (showOptions && options.length === 0) {
                throw new Error('Add at least one option for select/multi-select attributes.');
            }
            const created = await api.createAttribute({
                name: name.trim(),
                type,
                access_mode: accessMode,
                options: showOptions ? options.map((n) => ({name: n})) : undefined,
            });
            await onCreated(created);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setBusy(false);
        }
    }, [name, type, accessMode, options, showOptions, onCreated]);

    return (
        <div className='AttrDetail'>
            <header className='AttrDetail__header'>
                <h2>{'Create attribute'}</h2>
                <p>{'Define the schema for a new Custom Profile Attribute. You will be its owner.'}</p>
            </header>

            <div className='AttrDetail__field'>
                <label>{'Name'}</label>
                <input
                    className='form-control'
                    type='text'
                    value={name}
                    placeholder='e.g. Department'
                    onChange={(e) => setName(e.target.value)}
                />
            </div>

            <div className='AttrDetail__field'>
                <label>{'Type'}</label>
                <select
                    className='form-control'
                    value={type}
                    onChange={(e) => setType(e.target.value as AttributeType)}
                >
                    {TYPE_OPTIONS.map((opt) => (
                        <option
                            key={opt.value}
                            value={opt.value}
                        >
                            {opt.label}
                        </option>
                    ))}
                </select>
                <p className='AttrDetail__hint'>{'Field types cannot be changed after creation.'}</p>
            </div>

            {showOptions && (
                <div className='AttrDetail__field'>
                    <label>{'Options'}</label>
                    <div className='AttrDetail__option-row'>
                        <input
                            className='form-control'
                            type='text'
                            value={optionInput}
                            placeholder='Add option name'
                            onKeyDown={(e) => {
                                if (e.key === 'Enter') {
                                    e.preventDefault();
                                    if (optionInput.trim()) {
                                        setOptions((prev) => [...prev, optionInput.trim()]);
                                        setOptionInput('');
                                    }
                                }
                            }}
                            onChange={(e) => setOptionInput(e.target.value)}
                        />
                        <button
                            type='button'
                            className='AttrTab__secondary-button'
                            disabled={!optionInput.trim()}
                            onClick={() => {
                                setOptions((prev) => [...prev, optionInput.trim()]);
                                setOptionInput('');
                            }}
                        >
                            {'Add'}
                        </button>
                    </div>
                    <ul className='AttrDetail__option-list'>
                        {options.map((opt, idx) => (
                            <li
                                key={`${opt}-${idx}`}
                                className='AttrDetail__option-chip'
                            >
                                <span>{opt}</span>
                                <button
                                    type='button'
                                    aria-label={`Remove ${opt}`}
                                    onClick={() => setOptions((prev) => prev.filter((_, i) => i !== idx))}
                                >
                                    {'×'}
                                </button>
                            </li>
                        ))}
                    </ul>
                </div>
            )}

            <div className='AttrDetail__field'>
                <label>{'Access mode'}</label>
                <select
                    className='form-control'
                    value={accessMode}
                    onChange={(e) => setAccessMode(e.target.value)}
                >
                    {ACCESS_MODE_OPTIONS.map((opt) => (
                        <option
                            key={opt.value || 'public'}
                            value={opt.value}
                            disabled={opt.value === 'shared_only' && !allowSharedOnly}
                        >
                            {opt.label}
                        </option>
                    ))}
                </select>
            </div>

            {error && <div className='AttrDetail__error'>{error}</div>}

            <div className='AttrDetail__actions'>
                <button
                    type='button'
                    className='AttrTab__secondary-button'
                    disabled={busy}
                    onClick={onCancel}
                >
                    {'Cancel'}
                </button>
                <button
                    type='button'
                    className='AttrTab__primary-button'
                    disabled={busy || !name.trim()}
                    onClick={submit}
                >
                    {busy ? 'Creating…' : 'Create attribute'}
                </button>
            </div>
        </div>
    );
};

const AttributeDetail: React.FC<{
    attribute: AttributeView;
    refreshAttributes: () => Promise<void>;
    onDeleted: () => Promise<void>;
}> = ({attribute, refreshAttributes, onDeleted}) => {
    const isOwner = attribute.caller_role === 'owner';

    const [name, setName] = useState(attribute.name);
    const [accessMode, setAccessMode] = useState(attribute.access_mode);
    const [options, setOptions] = useState<AttributeOption[]>(attribute.options);
    const [optionInput, setOptionInput] = useState('');
    const [savingMeta, setSavingMeta] = useState(false);
    const [deleting, setDeleting] = useState(false);
    const [error, setError] = useState<string | null>(null);

    useEffect(() => {
        setName(attribute.name);
        setAccessMode(attribute.access_mode);
        setOptions(attribute.options);
        setOptionInput('');
        setError(null);
    }, [attribute]);

    const showOptions = attribute.type === 'select' || attribute.type === 'multiselect';
    const dirty =
        name.trim() !== attribute.name ||
        accessMode !== attribute.access_mode ||
        JSON.stringify(options) !== JSON.stringify(attribute.options);

    const save = useCallback(async () => {
        try {
            setError(null);
            setSavingMeta(true);
            await api.updateAttribute(attribute.field_id, {
                name: name.trim(),
                access_mode: accessMode,
                options: showOptions ? options : undefined,
            });
            await refreshAttributes();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setSavingMeta(false);
        }
    }, [attribute.field_id, name, accessMode, options, showOptions, refreshAttributes]);

    const remove = useCallback(async () => {
        // eslint-disable-next-line no-alert
        if (!window.confirm(`Delete attribute "${attribute.name}"? Any values stored on users will also be removed.`)) {
            return;
        }
        try {
            setError(null);
            setDeleting(true);
            await api.deleteAttribute(attribute.field_id);
            await onDeleted();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setDeleting(false);
        }
    }, [attribute.field_id, attribute.name, onDeleted]);

    return (
        <div className='AttrDetail'>
            <header className='AttrDetail__header'>
                <div className='AttrDetail__title-row'>
                    <h2>{attribute.name}</h2>
                    <RoleBadge role={attribute.caller_role}/>
                </div>
                <p>
                    {isOwner ?
                        'Edit the attribute schema and manage delegates. Delegates can assign values to users but cannot change the schema.' :
                        `Owned by ${attribute.owner ? userDisplayName(attribute.owner) : 'unknown'}. You can assign this attribute's values to users from the Users tab.`}
                </p>
            </header>

            <div className='AttrDetail__field'>
                <label>{'Type'}</label>
                <input
                    className='form-control'
                    type='text'
                    value={labelForType(attribute.type)}
                    disabled={true}
                />
            </div>

            <div className='AttrDetail__field'>
                <label>{'Name'}</label>
                <input
                    className='form-control'
                    type='text'
                    value={name}
                    disabled={!isOwner || savingMeta}
                    onChange={(e) => setName(e.target.value)}
                />
            </div>

            {showOptions && (
                <div className='AttrDetail__field'>
                    <label>{'Options'}</label>
                    {isOwner && (
                        <div className='AttrDetail__option-row'>
                            <input
                                className='form-control'
                                type='text'
                                value={optionInput}
                                placeholder='Add option name'
                                onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                        e.preventDefault();
                                        if (optionInput.trim()) {
                                            setOptions((prev) => [...prev, {name: optionInput.trim()}]);
                                            setOptionInput('');
                                        }
                                    }
                                }}
                                onChange={(e) => setOptionInput(e.target.value)}
                            />
                            <button
                                type='button'
                                className='AttrTab__secondary-button'
                                disabled={!optionInput.trim()}
                                onClick={() => {
                                    setOptions((prev) => [...prev, {name: optionInput.trim()}]);
                                    setOptionInput('');
                                }}
                            >
                                {'Add'}
                            </button>
                        </div>
                    )}
                    <ul className='AttrDetail__option-list'>
                        {options.map((opt, idx) => (
                            <li
                                key={opt.id ?? `${opt.name}-${idx}`}
                                className='AttrDetail__option-chip'
                            >
                                <span>{opt.name}</span>
                                {isOwner && (
                                    <button
                                        type='button'
                                        aria-label={`Remove ${opt.name}`}
                                        onClick={() => setOptions((prev) => prev.filter((_, i) => i !== idx))}
                                    >
                                        {'×'}
                                    </button>
                                )}
                            </li>
                        ))}
                    </ul>
                    <p className='AttrDetail__hint'>
                        {'Existing options are referenced by stored values. Removing an option deletes it for everyone.'}
                    </p>
                </div>
            )}

            <div className='AttrDetail__field'>
                <label>{'Access mode'}</label>
                <select
                    className='form-control'
                    value={accessMode}
                    disabled={!isOwner || savingMeta}
                    onChange={(e) => setAccessMode(e.target.value)}
                >
                    {ACCESS_MODE_OPTIONS.map((opt) => (
                        <option
                            key={opt.value || 'public'}
                            value={opt.value}
                            disabled={opt.value === 'shared_only' && !showOptions}
                        >
                            {opt.label}
                        </option>
                    ))}
                </select>
            </div>

            {isOwner && (
                <DelegateManager
                    fieldID={attribute.field_id}
                    delegates={attribute.delegates}
                    onChanged={refreshAttributes}
                />
            )}

            {error && <div className='AttrDetail__error'>{error}</div>}

            {isOwner && (
                <div className='AttrDetail__actions'>
                    <button
                        type='button'
                        className='AttrTab__danger-button'
                        disabled={deleting}
                        onClick={remove}
                    >
                        {deleting ? 'Deleting…' : 'Delete attribute'}
                    </button>
                    <button
                        type='button'
                        className='AttrTab__primary-button'
                        disabled={savingMeta || !dirty || !name.trim()}
                        onClick={save}
                    >
                        {savingMeta ? 'Saving…' : 'Save changes'}
                    </button>
                </div>
            )}
        </div>
    );
};

const DelegateManager: React.FC<{
    fieldID: string;
    delegates: AttributeView['delegates'];
    onChanged: () => Promise<void>;
}> = ({fieldID, delegates, onChanged}) => {
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const remove = useCallback(async (userID: string) => {
        try {
            setError(null);
            setBusy(true);
            await api.removeDelegate(fieldID, userID);
            await onChanged();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setBusy(false);
        }
    }, [fieldID, onChanged]);

    const add = useCallback(async (userID: string) => {
        try {
            setError(null);
            setBusy(true);
            await api.addDelegate(fieldID, userID);
            await onChanged();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setBusy(false);
        }
    }, [fieldID, onChanged]);

    return (
        <div className='AttrDetail__field'>
            <label>{'Delegated assignees'}</label>
            <p className='AttrDetail__hint'>
                {'Delegates can assign this attribute to users from the Users tab. They cannot edit the schema.'}
            </p>
            <div className='AttrDetail__chips'>
                {delegates.length === 0 && (
                    <span className='AttrDetail__placeholder'>{'No delegates yet.'}</span>
                )}
                {delegates.map((d) => (
                    <span
                        key={d.user_id}
                        className='AttrDetail__chip'
                    >
                        {userDisplayName(d)}
                        <span className='AttrDetail__chip-meta'>{` @${d.username}`}</span>
                        <button
                            type='button'
                            aria-label={`Remove ${d.username}`}
                            disabled={busy}
                            onClick={() => remove(d.user_id)}
                        >
                            {'×'}
                        </button>
                    </span>
                ))}
            </div>
            <UserPicker
                placeholder='Add a delegate…'
                disabled={busy}
                excludeUserIDs={delegates.map((d) => d.user_id)}
                onSelect={(u) => add(u.id)}
            />
            {error && <div className='AttrDetail__error'>{error}</div>}
        </div>
    );
};

export default AttributesTab;
