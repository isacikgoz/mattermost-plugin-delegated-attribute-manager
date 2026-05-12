// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React from 'react';

import type {AttributeFieldType, AttributeOption} from '../../api/client';

export type ValueDescriptor = {
    fieldID: string;
    name: string;
    type: AttributeFieldType;
    options: AttributeOption[];
    readOnly: boolean;
};

type Props = {
    descriptor: ValueDescriptor;
    value: unknown;
    onChange: (value: unknown) => void;
};

// ValueEditor renders the right input for a CPA value based on its
// type. The shape of `value` matches the way Mattermost stores it: a
// string for text/select, or an array of strings for multiselect.
// `null` represents "no value yet". The plugin only manages text /
// select / multiselect attributes (see api/client.ts:AttributeFieldType).
const ValueEditor: React.FC<Props> = ({descriptor, value, onChange}) => {
    const disabled = descriptor.readOnly;

    switch (descriptor.type) {
    case 'text':
        return (
            <input
                type='text'
                className='form-control ValueEditor__input'
                value={asString(value)}
                disabled={disabled}
                placeholder={disabled ? '' : 'Enter a value'}
                onChange={(e) => onChange(e.target.value || null)}
            />
        );

    case 'select':
        return (
            <select
                className='form-control ValueEditor__input'
                value={asString(value)}
                disabled={disabled}
                onChange={(e) => onChange(e.target.value || null)}
            >
                <option value=''>{disabled ? '—' : 'Select an option…'}</option>
                {descriptor.options.map((opt) => (
                    <option
                        key={opt.id}
                        value={opt.id}
                    >
                        {opt.name}
                    </option>
                ))}
            </select>
        );

    case 'multiselect': {
        const selected = new Set(asStringArray(value));
        return (
            <div className='ValueEditor__multiselect'>
                {descriptor.options.length === 0 && (
                    <span className='ValueEditor__placeholder'>{'No options defined.'}</span>
                )}
                {descriptor.options.map((opt) => {
                    const id = opt.id;
                    const checked = selected.has(id);
                    return (
                        <label
                            key={opt.id}
                            className={`ValueEditor__check ${checked ? 'is-checked' : ''}`}
                        >
                            <input
                                type='checkbox'
                                disabled={disabled}
                                checked={checked}
                                onChange={(e) => {
                                    const next = new Set(selected);
                                    if (e.target.checked) {
                                        next.add(id);
                                    } else {
                                        next.delete(id);
                                    }
                                    const arr = Array.from(next).filter(Boolean);
                                    onChange(arr.length === 0 ? null : arr);
                                }}
                            />
                            <span>{opt.name}</span>
                        </label>
                    );
                })}
            </div>
        );
    }

    default:
        // The TS union prevents this at the call site; included to
        // surface server-side drift (e.g. a stored type the plugin no
        // longer understands) without crashing the whole row.
        return (
            <span className='ValueEditor__placeholder'>{`Unsupported type: ${descriptor.type}`}</span>
        );
    }
};

function asString(value: unknown): string {
    if (value === null || value === undefined) {
        return '';
    }
    if (typeof value === 'string') {
        return value;
    }
    return '';
}

function asStringArray(value: unknown): string[] {
    if (Array.isArray(value)) {
        return value.filter((v): v is string => typeof v === 'string');
    }
    return [];
}

export default ValueEditor;
