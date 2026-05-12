// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useCallback, useEffect, useMemo, useState} from 'react';

import UserPicker from './user_picker';

import type {
    AttributeAccessMode,
    AttributeFieldType,
    AttributeOption,
    AttributeResponse,
    CallerRole,
    CreateAttributeInput,
    MeResponse,
    UserBrief,
} from '../../api/client';
import {api, userDisplayName} from '../../api/client';

type Props = {
    me: MeResponse;
    attributes: AttributeResponse[];
    refreshAttributes: () => Promise<void>;
};

type Mode =
    | {kind: 'idle'}
    | {kind: 'create'}
    | {kind: 'edit'; fieldID: string}
    | {kind: 'delegates'; fieldID: string};

// TYPE_OPTIONS lists the field types this plugin supports. Mattermost
// has more (date, user, multiuser) but the plugin deliberately
// restricts itself to the three text/select shapes; the server
// rejects anything else with a 400.
const TYPE_OPTIONS: Array<{value: AttributeFieldType; label: string}> = [
    {value: 'text', label: 'Text'},
    {value: 'select', label: 'Select (single)'},
    {value: 'multiselect', label: 'Multi-select'},
];

const ACCESS_MODE_OPTIONS: Array<{value: AttributeAccessMode; label: string; allowedFor: AttributeFieldType[] | 'all'}> = [
    {value: '', label: 'Public — visible to everyone', allowedFor: 'all'},
    {value: 'shared_only', label: 'Shared only — values visible only when shared (multi-select only)', allowedFor: ['select', 'multiselect']},
    {value: 'source_only', label: 'Source only — only this plugin can read values', allowedFor: 'all'},
];

// AttributesTab mirrors the structure of System Console > Site
// Configuration > User Attributes ("system_properties"): a table of all
// attributes with name/type/options/actions, plus an "Add attribute"
// affordance below. Owners get inline-editable rows; delegates see
// metadata they cannot mutate. Delegate management is the only piece
// of UI that's net-new versus mattermost-server's admin console.
const AttributesTab: React.FC<Props> = ({me, attributes, refreshAttributes}) => {
    const [mode, setMode] = useState<Mode>({kind: 'idle'});

    // Drop the active panel if the underlying attribute disappears
    // (e.g. somebody else deleted it).
    useEffect(() => {
        if (mode.kind === 'edit' || mode.kind === 'delegates') {
            const exists = attributes.some((a) => a.id === mode.fieldID);
            if (!exists) {
                setMode({kind: 'idle'});
            }
        }
    }, [attributes, mode]);

    const ownedCount = useMemo(
        () => attributes.filter((a) => a.caller_role === 'owner').length,
        [attributes],
    );

    return (
        <div className='AttrTable'>
            <header className='AttrTable__header'>
                <div>
                    <h3>{'Attributes'}</h3>
                    <p className='AttrTable__hint'>
                        {me.is_owner ?
                            `You own ${ownedCount} attribute${ownedCount === 1 ? '' : 's'}. Delegated attributes appear here too if other owners have granted you assignment rights.` :
                            'These are attributes that owners have delegated to you. You can assign their values from the Users tab; only the owner can change the schema.'}
                    </p>
                </div>
                {me.can_create_attributes && (
                    <button
                        type='button'
                        className='AttrTable__primary-button'
                        onClick={() => setMode({kind: 'create'})}
                    >
                        <i className='icon icon-plus'/>
                        {'Add attribute'}
                    </button>
                )}
            </header>

            <div className='AttrTable__scroll'>
                <table className='AttrTable__table'>
                    <thead>
                        <tr>
                            <th>{'Attribute'}</th>
                            <th>{'Type'}</th>
                            <th>{'Values'}</th>
                            <th>{'Delegates'}</th>
                            <th>{'Owner'}</th>
                            <th className='AttrTable__actions-col'>{'Actions'}</th>
                        </tr>
                    </thead>
                    <tbody>
                        {attributes.length === 0 && (
                            <tr>
                                <td
                                    colSpan={6}
                                    className='AttrTable__empty-row'
                                >
                                    {me.can_create_attributes ?
                                        'No attributes yet. Click "Add attribute" to create one.' :
                                        'No attributes have been delegated to you.'}
                                </td>
                            </tr>
                        )}
                        {attributes.map((attr) => (
                            <AttributeRow
                                key={attr.id}
                                attr={attr}
                                onEdit={() => setMode({kind: 'edit', fieldID: attr.id})}
                                onManageDelegates={() => setMode({kind: 'delegates', fieldID: attr.id})}
                                onDeleted={async () => {
                                    setMode({kind: 'idle'});
                                    await refreshAttributes();
                                }}
                            />
                        ))}
                    </tbody>
                </table>
            </div>

            {mode.kind === 'create' && (
                <CreateAttributePanel
                    onCancel={() => setMode({kind: 'idle'})}
                    onCreated={async () => {
                        setMode({kind: 'idle'});
                        await refreshAttributes();
                    }}
                />
            )}
            {mode.kind === 'edit' && (() => {
                const attr = attributes.find((a) => a.id === mode.fieldID);
                if (!attr) {
                    return null;
                }
                return (
                    <EditAttributePanel
                        key={attr.id}
                        attr={attr}
                        onCancel={() => setMode({kind: 'idle'})}
                        onSaved={async () => {
                            setMode({kind: 'idle'});
                            await refreshAttributes();
                        }}
                    />
                );
            })()}
            {mode.kind === 'delegates' && (() => {
                const attr = attributes.find((a) => a.id === mode.fieldID);
                if (!attr) {
                    return null;
                }
                return (
                    <DelegatesPanel
                        key={attr.id}
                        attr={attr}
                        onClose={() => setMode({kind: 'idle'})}
                        onChanged={refreshAttributes}
                    />
                );
            })()}
        </div>
    );
};

const AttributeRow: React.FC<{
    attr: AttributeResponse;
    onEdit: () => void;
    onManageDelegates: () => void;
    onDeleted: () => Promise<void>;
}> = ({attr, onEdit, onManageDelegates, onDeleted}) => {
    const [deleting, setDeleting] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const isOwner = attr.caller_role === 'owner';
    const options = attr.attrs.options ?? [];
    const isSelectType = attr.type === 'select' || attr.type === 'multiselect';

    const remove = useCallback(async () => {
        // eslint-disable-next-line no-alert
        if (!window.confirm(`Delete attribute "${attr.name}"? Any stored values will also be removed.`)) {
            return;
        }
        try {
            setError(null);
            setDeleting(true);
            await api.deleteAttribute(attr.id);
            await onDeleted();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setDeleting(false);
        }
    }, [attr.id, attr.name, onDeleted]);

    return (
        <tr>
            <td>
                <div className='AttrTable__name'>
                    <span className='AttrTable__name-text'>{attr.name}</span>
                    <RoleBadge role={attr.caller_role}/>
                </div>
                {error && <div className='AttrDetail__error'>{error}</div>}
            </td>
            <td>
                <span className='AttrTable__type-badge'>{labelForType(attr.type)}</span>
            </td>
            <td>
                {isSelectType ? (
                    <div className='AttrTable__chip-row'>
                        {options.length === 0 && (
                            <span className='AttrTable__muted'>{'No options'}</span>
                        )}
                        {options.slice(0, 4).map((opt) => (
                            <span
                                key={opt.id}
                                className='AttrTable__inline-chip'
                            >
                                {opt.name}
                            </span>
                        ))}
                        {options.length > 4 && (
                            <span className='AttrTable__muted'>{`+${options.length - 4} more`}</span>
                        )}
                    </div>
                ) : (
                    <span className='AttrTable__muted'>{'—'}</span>
                )}
            </td>
            <td>
                {attr.delegates.length === 0 ? (
                    <span className='AttrTable__muted'>{'None'}</span>
                ) : (
                    <span className='AttrTable__delegate-count'>{`${attr.delegates.length} user${attr.delegates.length === 1 ? '' : 's'}`}</span>
                )}
            </td>
            <td>
                <span className='AttrTable__owner'>
                    {attr.owner ? userDisplayName(attr.owner) : 'Unknown'}
                </span>
            </td>
            <td className='AttrTable__actions-col'>
                {isOwner ? (
                    <div className='AttrTable__row-actions'>
                        <button
                            type='button'
                            className='AttrTable__icon-button'
                            title='Edit attribute'
                            onClick={onEdit}
                        >
                            <i className='icon icon-pencil-outline'/>
                        </button>
                        <button
                            type='button'
                            className='AttrTable__icon-button'
                            title='Manage delegates'
                            onClick={onManageDelegates}
                        >
                            <i className='icon icon-account-multiple-outline'/>
                        </button>
                        <button
                            type='button'
                            className='AttrTable__icon-button AttrTable__icon-button--danger'
                            title='Delete attribute'
                            disabled={deleting}
                            onClick={remove}
                        >
                            <i className='icon icon-trash-can-outline'/>
                        </button>
                    </div>
                ) : (
                    <span className='AttrTable__muted'>{'Read-only'}</span>
                )}
            </td>
        </tr>
    );
};

const RoleBadge: React.FC<{role: CallerRole}> = ({role}) => {
    if (!role) {
        return null;
    }
    const className = role === 'owner' ? 'RoleBadge RoleBadge--owner' : 'RoleBadge RoleBadge--delegate';
    return <span className={className}>{role === 'owner' ? 'Owner' : 'Delegate'}</span>;
};

function labelForType(type: AttributeFieldType): string {
    return TYPE_OPTIONS.find((o) => o.value === type)?.label ?? type;
}

const CreateAttributePanel: React.FC<{
    onCancel: () => void;
    onCreated: () => Promise<void>;
}> = ({onCancel, onCreated}) => {
    const [name, setName] = useState('');
    const [type, setType] = useState<AttributeFieldType>('text');
    const [accessMode, setAccessMode] = useState<AttributeAccessMode>('');
    const [optionInput, setOptionInput] = useState('');
    const [optionNames, setOptionNames] = useState<string[]>([]);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const showOptions = type === 'select' || type === 'multiselect';

    const submit = useCallback(async () => {
        try {
            setError(null);
            setBusy(true);
            if (showOptions && optionNames.length === 0) {
                throw new Error('Add at least one option for select/multi-select attributes.');
            }

            // The server's SanitizeAndValidate auto-fills option ids
            // so we send empty strings here.
            const newOptions = showOptions ? optionNames.map((n) => ({id: '', name: n})) : undefined;
            const input: CreateAttributeInput = {
                name: name.trim(),
                type,
                attrs: {
                    access_mode: accessMode,
                    options: newOptions,
                },
            };
            await api.createAttribute(input);
            await onCreated();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setBusy(false);
        }
    }, [name, type, accessMode, optionNames, showOptions, onCreated]);

    return (
        <div className='AttrPanel'>
            <header className='AttrPanel__header'>
                <h2>{'Create attribute'}</h2>
                <p>{'Define the schema for a new Custom Profile Attribute. You will be its owner.'}</p>
            </header>

            <div className='AttrPanel__field'>
                <label>{'Name'}</label>
                <input
                    className='form-control'
                    type='text'
                    value={name}
                    placeholder='e.g. Department'
                    onChange={(e) => setName(e.target.value)}
                />
            </div>

            <div className='AttrPanel__field'>
                <label>{'Type'}</label>
                <select
                    className='form-control'
                    value={type}
                    onChange={(e) => setType(e.target.value as AttributeFieldType)}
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
                <p className='AttrPanel__hint'>{'Field types cannot be changed after creation.'}</p>
            </div>

            {showOptions && (
                <OptionsEditor
                    optionNames={optionNames}
                    onChange={setOptionNames}
                    optionInput={optionInput}
                    setOptionInput={setOptionInput}
                />
            )}

            <AccessModeField
                type={type}
                value={accessMode}
                onChange={setAccessMode}
            />

            {error && <div className='AttrPanel__error'>{error}</div>}

            <div className='AttrPanel__actions'>
                <button
                    type='button'
                    className='AttrTable__secondary-button'
                    disabled={busy}
                    onClick={onCancel}
                >
                    {'Cancel'}
                </button>
                <button
                    type='button'
                    className='AttrTable__primary-button'
                    disabled={busy || !name.trim()}
                    onClick={submit}
                >
                    {busy ? 'Creating…' : 'Create attribute'}
                </button>
            </div>
        </div>
    );
};

const EditAttributePanel: React.FC<{
    attr: AttributeResponse;
    onCancel: () => void;
    onSaved: () => Promise<void>;
}> = ({attr, onCancel, onSaved}) => {
    const [name, setName] = useState(attr.name);
    const [accessMode, setAccessMode] = useState<AttributeAccessMode>(
        (attr.attrs.access_mode ?? '') as AttributeAccessMode,
    );
    const [options, setOptions] = useState<AttributeOption[]>(attr.attrs.options ?? []);
    const [optionInput, setOptionInput] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const showOptions = attr.type === 'select' || attr.type === 'multiselect';
    const dirty =
        name.trim() !== attr.name ||
        accessMode !== ((attr.attrs.access_mode ?? '') as AttributeAccessMode) ||
        JSON.stringify(options) !== JSON.stringify(attr.attrs.options ?? []);

    const save = useCallback(async () => {
        try {
            setError(null);
            setBusy(true);
            await api.updateAttribute(attr.id, {
                name: name.trim(),
                attrs: {
                    access_mode: accessMode,
                    ...(showOptions ? {options} : {}),
                },
            });
            await onSaved();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setBusy(false);
        }
    }, [attr.id, name, accessMode, options, showOptions, onSaved]);

    return (
        <div className='AttrPanel'>
            <header className='AttrPanel__header'>
                <div className='AttrPanel__title-row'>
                    <h2>{`Edit "${attr.name}"`}</h2>
                    <RoleBadge role={attr.caller_role}/>
                </div>
                <p>{'Change the attribute schema. Type cannot be changed after creation.'}</p>
            </header>

            <div className='AttrPanel__field'>
                <label>{'Type'}</label>
                <input
                    className='form-control'
                    type='text'
                    value={labelForType(attr.type)}
                    disabled={true}
                />
            </div>

            <div className='AttrPanel__field'>
                <label>{'Name'}</label>
                <input
                    className='form-control'
                    type='text'
                    value={name}
                    disabled={busy}
                    onChange={(e) => setName(e.target.value)}
                />
            </div>

            {showOptions && (
                <ExistingOptionsEditor
                    options={options}
                    onChange={setOptions}
                    optionInput={optionInput}
                    setOptionInput={setOptionInput}
                />
            )}

            <AccessModeField
                type={attr.type}
                value={accessMode}
                onChange={setAccessMode}
                disabled={busy}
            />

            {error && <div className='AttrPanel__error'>{error}</div>}

            <div className='AttrPanel__actions'>
                <button
                    type='button'
                    className='AttrTable__secondary-button'
                    disabled={busy}
                    onClick={onCancel}
                >
                    {'Cancel'}
                </button>
                <button
                    type='button'
                    className='AttrTable__primary-button'
                    disabled={busy || !dirty || !name.trim()}
                    onClick={save}
                >
                    {busy ? 'Saving…' : 'Save changes'}
                </button>
            </div>
        </div>
    );
};

const DelegatesPanel: React.FC<{
    attr: AttributeResponse;
    onClose: () => void;
    onChanged: () => Promise<void>;
}> = ({attr, onClose, onChanged}) => {
    const [delegates, setDelegates] = useState<UserBrief[]>(attr.delegates);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);

    useEffect(() => {
        setDelegates(attr.delegates);
    }, [attr.delegates]);

    const add = useCallback(async (userID: string) => {
        try {
            setError(null);
            setBusy(true);
            const resp = await api.addDelegate(attr.id, userID);
            setDelegates(resp.delegates);
            await onChanged();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setBusy(false);
        }
    }, [attr.id, onChanged]);

    const remove = useCallback(async (userID: string) => {
        try {
            setError(null);
            setBusy(true);
            const resp = await api.removeDelegate(attr.id, userID);
            setDelegates(resp.delegates);
            await onChanged();
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setBusy(false);
        }
    }, [attr.id, onChanged]);

    return (
        <div className='AttrPanel'>
            <header className='AttrPanel__header'>
                <div className='AttrPanel__title-row'>
                    <h2>{`Delegates for "${attr.name}"`}</h2>
                    <RoleBadge role='owner'/>
                </div>
                <p>{'Delegates can assign this attribute\'s values to users from the Users tab. They cannot change the schema.'}</p>
            </header>

            <div className='AttrPanel__field'>
                <label>{'Current delegates'}</label>
                <div className='AttrPanel__chips'>
                    {delegates.length === 0 && (
                        <span className='AttrPanel__placeholder'>{'No delegates yet.'}</span>
                    )}
                    {delegates.map((d) => (
                        <span
                            key={d.user_id}
                            className='AttrPanel__chip'
                        >
                            {userDisplayName(d)}
                            <span className='AttrPanel__chip-meta'>{` @${d.username}`}</span>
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
            </div>

            <div className='AttrPanel__field'>
                <label>{'Add a delegate'}</label>
                <UserPicker
                    placeholder='Search by name, username, or email…'
                    disabled={busy}
                    excludeUserIDs={delegates.map((d) => d.user_id)}
                    onSelect={(u) => add(u.id)}
                />
            </div>

            {error && <div className='AttrPanel__error'>{error}</div>}

            <div className='AttrPanel__actions'>
                <button
                    type='button'
                    className='AttrTable__secondary-button'
                    onClick={onClose}
                >
                    {'Done'}
                </button>
            </div>
        </div>
    );
};

const AccessModeField: React.FC<{
    type: AttributeFieldType;
    value: AttributeAccessMode;
    onChange: (v: AttributeAccessMode) => void;
    disabled?: boolean;
}> = ({type, value, onChange, disabled}) => (
    <div className='AttrPanel__field'>
        <label>{'Access mode'}</label>
        <select
            className='form-control'
            value={value}
            disabled={disabled}
            onChange={(e) => onChange(e.target.value as AttributeAccessMode)}
        >
            {ACCESS_MODE_OPTIONS.map((opt) => {
                const allowed = opt.allowedFor === 'all' || opt.allowedFor.includes(type);
                return (
                    <option
                        key={opt.value || 'public'}
                        value={opt.value}
                        disabled={!allowed}
                    >
                        {opt.label}
                    </option>
                );
            })}
        </select>
    </div>
);

// OptionsEditor is the create-form variant -- options don't have ids
// yet because the server assigns them on creation.
const OptionsEditor: React.FC<{
    optionNames: string[];
    onChange: (names: string[]) => void;
    optionInput: string;
    setOptionInput: (s: string) => void;
}> = ({optionNames, onChange, optionInput, setOptionInput}) => {
    const add = useCallback(() => {
        const trimmed = optionInput.trim();
        if (!trimmed) {
            return;
        }
        onChange([...optionNames, trimmed]);
        setOptionInput('');
    }, [optionInput, optionNames, onChange, setOptionInput]);

    return (
        <div className='AttrPanel__field'>
            <label>{'Options'}</label>
            <div className='AttrPanel__option-row'>
                <input
                    className='form-control'
                    type='text'
                    value={optionInput}
                    placeholder='Add option name'
                    onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            add();
                        }
                    }}
                    onChange={(e) => setOptionInput(e.target.value)}
                />
                <button
                    type='button'
                    className='AttrTable__secondary-button'
                    disabled={!optionInput.trim()}
                    onClick={add}
                >
                    {'Add'}
                </button>
            </div>
            <ul className='AttrPanel__option-list'>
                {optionNames.map((name, idx) => (
                    <li
                        key={name}
                        className='AttrPanel__chip'
                    >
                        <span>{name}</span>
                        <button
                            type='button'
                            aria-label={`Remove ${name}`}
                            onClick={() => onChange(optionNames.filter((_, i) => i !== idx))}
                        >
                            {'×'}
                        </button>
                    </li>
                ))}
            </ul>
        </div>
    );
};

// ExistingOptionsEditor is the edit-form variant -- options carry
// stable ids so we preserve them through round-trip edits.
const ExistingOptionsEditor: React.FC<{
    options: AttributeOption[];
    onChange: (opts: AttributeOption[]) => void;
    optionInput: string;
    setOptionInput: (s: string) => void;
}> = ({options, onChange, optionInput, setOptionInput}) => {
    // Empty id signals "new option" to the server, which will mint
    // an id during SanitizeAndValidate.
    const add = useCallback(() => {
        const trimmed = optionInput.trim();
        if (!trimmed) {
            return;
        }
        onChange([...options, {id: '', name: trimmed}]);
        setOptionInput('');
    }, [optionInput, options, onChange, setOptionInput]);

    return (
        <div className='AttrPanel__field'>
            <label>{'Options'}</label>
            <div className='AttrPanel__option-row'>
                <input
                    className='form-control'
                    type='text'
                    value={optionInput}
                    placeholder='Add option name'
                    onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            add();
                        }
                    }}
                    onChange={(e) => setOptionInput(e.target.value)}
                />
                <button
                    type='button'
                    className='AttrTable__secondary-button'
                    disabled={!optionInput.trim()}
                    onClick={add}
                >
                    {'Add'}
                </button>
            </div>
            <ul className='AttrPanel__option-list'>
                {options.map((opt, idx) => (
                    <li
                        key={opt.id || `new-${idx}`}
                        className='AttrPanel__chip'
                    >
                        <span>{opt.name}</span>
                        <button
                            type='button'
                            aria-label={`Remove ${opt.name}`}
                            onClick={() => onChange(options.filter((_, i) => i !== idx))}
                        >
                            {'×'}
                        </button>
                    </li>
                ))}
            </ul>
            <p className='AttrPanel__hint'>
                {'Existing options are referenced by stored values. Removing an option deletes it for everyone.'}
            </p>
        </div>
    );
};

export default AttributesTab;
