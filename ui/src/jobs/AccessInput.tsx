import {
    ArrayInput,
    AutocompleteInput,
    FormDataConsumer,
    SelectInput,
    SimpleFormIterator,
    required,
    useRecordContext,
} from 'react-admin';
import { levelChoices, managedTeams, useAccess } from '../access';

const toChoices = (names: string[]) => names.map(name => ({ id: name, name }));

// The team of the job and the list of other users and teams with access to it.
export const AccessInput = ({ access }: { access: NonNullable<ReturnType<typeof useAccess>> }) => {
    const record = useRecordContext();
    const isAdmin = access.me.role === 'admin';
    // A user can keep the current team, or move the job to a team they manage
    const teams = isAdmin
        ? access.teams
        : Array.from(new Set([record?.team, ...managedTeams(access.me)].filter(Boolean)));
    return (
        <>
            <SelectInput
                source="team"
                choices={toChoices(teams)}
                validate={isAdmin || (record && !record.team) ? undefined : required()}
                parse={value => value || ''}
                emptyText="No team"
                helperText={isAdmin
                    ? 'Members get their level in the team. Without a team, only admins and the list below have access.'
                    : 'Members get their level in the team.'}
                fullWidth
            />
            <ArrayInput source="access" label="Also share with">
                <SimpleFormIterator inline disableReordering>
                    <SelectInput
                        source="type"
                        label="User or team"
                        choices={[{ id: 'user', name: 'User' }, { id: 'team', name: 'Team' }]}
                        defaultValue="user"
                        validate={required()}
                        helperText={false}
                    />
                    <FormDataConsumer>
                        {({ scopedFormData }) => (
                            <AutocompleteInput
                                source="name"
                                choices={toChoices(scopedFormData?.type === 'team' ? access.teams : access.users)}
                                validate={required()}
                                helperText={false}
                                sx={{ minWidth: 220 }}
                            />
                        )}
                    </FormDataConsumer>
                    <SelectInput
                        source="level"
                        label="Access"
                        choices={levelChoices}
                        defaultValue="view"
                        validate={required()}
                        helperText={false}
                    />
                </SimpleFormIterator>
            </ArrayInput>
        </>
    );
};
