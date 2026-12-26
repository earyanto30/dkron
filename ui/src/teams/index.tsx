import {
    ArrayInput,
    AutocompleteInput,
    Create,
    Datagrid,
    Edit,
    FunctionField,
    List,
    SelectInput,
    SimpleForm,
    SimpleFormIterator,
    TextField,
    TextInput,
    required,
} from 'react-admin';
import GroupsIcon from '@mui/icons-material/Groups';
import { PageContainer, PageHeader } from '../layout/Page';
import { levelChoices, useAccess } from '../access';

const MembersInput = () => {
    const access = useAccess();
    return (
        <ArrayInput source="members" helperText="Level of each member in the jobs of the team">
            <SimpleFormIterator inline disableReordering>
                <AutocompleteInput
                    source="username"
                    label="User"
                    choices={(access?.users ?? []).map(name => ({ id: name, name }))}
                    validate={required()}
                    helperText={false}
                    sx={{ minWidth: 220 }}
                />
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
    );
};

const TeamList = () => (
    <PageContainer>
        <PageHeader
            icon={GroupsIcon}
            title="Teams"
            description="Give groups of users access to jobs."
        />
        {/* The API returns every team at once */}
        <List pagination={false} perPage={1000}>
            <Datagrid rowClick="edit" bulkActionButtons={false}>
                <TextField source="name" sortable={false} />
                <FunctionField
                    label="Members"
                    render={(team: any) =>
                        team.members.map((m: any) => `${m.username} (${m.level})`).join(', ') || '-'}
                />
            </Datagrid>
        </List>
    </PageContainer>
);

const TeamCreate = () => (
    <PageContainer>
        <Create redirect="list">
            <SimpleForm>
                <TextInput source="name" validate={required()} autoComplete="off" fullWidth />
                <MembersInput />
            </SimpleForm>
        </Create>
    </PageContainer>
);

const TeamEdit = () => (
    <PageContainer>
        <Edit mutationMode="pessimistic">
            <SimpleForm>
                <TextInput source="name" readOnly fullWidth />
                <MembersInput />
            </SimpleForm>
        </Edit>
    </PageContainer>
);

const teams = { list: TeamList, create: TeamCreate, edit: TeamEdit, icon: GroupsIcon };

export default teams;
