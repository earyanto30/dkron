import {
    Datagrid,
    TextField,
    NumberField,
    DateField,
    EditButton,
    Filter,
    TextInput,
    List,
    SelectInput,
    BulkDeleteButton,
    BooleanInput,
    FunctionField,
    Pagination,
    useRecordContext,
} from 'react-admin';
import { Fragment } from 'react';
import { Box, Chip, Typography } from '@mui/material';
import BulkRunButton from "./BulkRunButton";
import BulkToggleButton from "./BulkToggleButton";
import { DuplicateButton } from "./DuplicateButton";
import StatusField from "./StatusField";
import { styled } from '@mui/material/styles';
import UpdateIcon from '@mui/icons-material/Update';
import { PageContainer, PageHeader } from '../layout/Page';
import { canUseJob } from '../access';
import { BulkMoveButton, FolderTree } from './folders';

const JobFilter = (props: any) => (
    <Filter {...props}>
        <TextInput
            label="Search"
            source="q"
            alwaysOn
        />
        <SelectInput
            source="status"
            choices={[
                { id: 'success', name: 'Success' },
                { id: 'failed', name: 'Failed' },
                { id: 'partially_failed', name: 'Partly failed' },
                { id: 'untriggered', name: 'Not run yet' },
            ]}
        />
        <BooleanInput source="disabled"/>
    </Filter>
);

const JobBulkActionButtons = () => (
    <Fragment>
        <BulkRunButton />
        <BulkToggleButton />
        <BulkMoveButton />
        <BulkDeleteButton mutationMode="pessimistic" />
    </Fragment>
);

const JobPagination = (props: any) => <Pagination rowsPerPageOptions={[5, 10, 25, 50, 100]} {...props} />;

interface NextRunFieldProps {
    source: string;
    label?: string;
}

const NextRunField = ({ source, label }: NextRunFieldProps) => {
    const record = useRecordContext();

    if (record?.disabled) return <Chip size="small" label="Disabled" />;
    // Without a next run the API returns year 1 or 1970
    if (!record?.[source] || Date.parse(record[source]) <= 0) {
        return (
            <Typography component="span" variant="body2" color="text.secondary" sx={{ whiteSpace: 'nowrap' }}>
                {record?.schedule === '@manually' ? 'Manual trigger' : 'Not scheduled'}
            </Typography>
        );
    }

    return <DateField source={source} label={label} showTime />;
};

const TwoLines = ({ first, second }: { first: string; second?: string }) => (
    <>
        <Typography variant="body2">{first}</Typography>
        {second && <Typography variant="caption" color="text.secondary">{second}</Typography>}
    </>
);

// Only the icons, the text stays for screen readers.
// eslint-disable-next-line @typescript-eslint/no-unused-vars
const RowActions = (_props: { label?: string }) => (
    <Box
        sx={{
            display: 'flex',
            justifyContent: 'flex-end',
            '& .MuiButton-root': { minWidth: 0, p: 1, fontSize: 0 },
            '& .MuiButton-startIcon': { m: 0 },
        }}
    >
        <EditButton title="Edit" />
        <DuplicateButton />
    </Box>
);

const PREFIX = 'JobList';

const classes = {
    idCell: `${PREFIX}-idCell`,
    scheduleCell: `${PREFIX}-scheduleCell`,
};

const StyledDatagrid = styled(Datagrid)({
    [`& .${classes.idCell}`]: {
        minWidth: 150,
        whiteSpace: 'nowrap',
    },
    [`& .${classes.scheduleCell}`]: {
        minWidth: 130,
        whiteSpace: 'nowrap',
    },
    '& .RaDatagrid-headerCell': {
        backgroundColor: '#f7fafc',
        fontWeight: 600,
        fontSize: '0.75rem',
        textTransform: 'uppercase',
        letterSpacing: '0.05em',
        color: '#4a5568',
    },
    '& .RaDatagrid-row': {
        '&:hover': {
            backgroundColor: '#f7fafc',
        },
    },
    '& .RaDatagrid-rowCell': {
        borderBottom: '1px solid #e2e8f0',
    },
    // Only the table scrolls; the bulk toolbar must stay outside the scroll container.
    '& .RaDatagrid-tableWrapper': {
        overflowX: 'auto',
    },
    '& .RaDatagrid-table': {
        minWidth: 1280,
        // The borders of the sticky cells don't move with them otherwise
        borderCollapse: 'separate',
    },
    // The actions are always visible while the other columns scroll.
    '@media (min-width: 600px)': {
        '& tr > :last-child': {
            position: 'sticky',
            right: 0,
            borderLeft: '1px solid #e2e8f0',
        },
        '& .RaDatagrid-row > :last-child': {
            backgroundColor: '#ffffff',
        },
    },
});

const JobList = (props: any) => {
    return (
        <PageContainer>
            <PageHeader
                icon={UpdateIcon}
                title="Scheduled Jobs"
                description="Manage schedules, execution status and job configuration."
            />
            <List
                {...props}
                filters={<JobFilter />}
                aside={<FolderTree />}
                pagination={<JobPagination />}
                sx={{
                    flexDirection: { xs: 'column', md: 'row' },
                    '& .RaList-main': {
                        boxShadow: '0 1px 3px 0 rgba(0, 0, 0, 0.1), 0 1px 2px 0 rgba(0, 0, 0, 0.06)',
                        borderRadius: 3,
                        border: '1px solid #e2e8f0',
                        overflow: 'hidden',
                        width: '100%',
                        maxWidth: '100%',
                        minWidth: 0,
                    },
                    '& .RaList-actions': {
                        minHeight: 64,
                        px: { xs: 2, sm: 3 },
                        py: 1.5,
                        m: 0,
                        gap: 1,
                        flexDirection: { xs: 'column', sm: 'row' },
                        alignItems: { xs: 'stretch', sm: 'center' },
                        flexWrap: { xs: 'nowrap', sm: 'wrap' },
                        borderBottom: '1px solid',
                        borderColor: 'divider',
                    },
                    '& .RaList-actions > form': {
                        width: { xs: '100%', sm: 'auto' },
                        flex: { sm: '0 1 auto' },
                    },
                    '& .RaList-actions > form .MuiFormControl-root': {
                        width: { xs: '100%', sm: 210 },
                    },
                    '& .RaList-actions > .MuiToolbar-root': {
                        width: { xs: '100%', sm: 'auto' },
                        minHeight: { xs: 40, sm: 56 },
                        height: { xs: 40, sm: 'auto' },
                        p: 0,
                        justifyContent: { xs: 'flex-end', sm: 'initial' },
                    },
                    '& .RaList-content': {
                        boxShadow: 'none',
                        borderRadius: 0,
                        // The bulk toolbar slides above the grid when jobs are selected.
                        overflow: 'visible',
                    },
                }}
            >
                <StyledDatagrid rowClick="show" bulkActionButtons={<JobBulkActionButtons />}
                    isRowSelectable={record => canUseJob(record, 'manage')}>
                    <FunctionField source="id" label="Job" cellClassName={classes.idCell} headerClassName={classes.idCell}
                        render={(job: any) => <TwoLines first={job.name} second={job.displayname} />} />
                    <StatusField label="Status" />
                    <FunctionField source="schedule" cellClassName={classes.scheduleCell} headerClassName={classes.scheduleCell}
                        render={(job: any) => <TwoLines first={job.schedule || `After ${job.parent_job}`} second={job.timezone} />} />
                    <NextRunField source="next" label="Next run" />
                    <DateField source="last_success" showTime />
                    <DateField source="last_error" showTime />
                    <TextField source="folder" sortable={false} emptyText="-" />
                    {window.DKRON_ACL_ENABLED && <TextField source="team" sortable={false} emptyText="-" />}
                    <NumberField source="success_count" />
                    <NumberField source="error_count" />
                    <RowActions label="Actions" />
                </StyledDatagrid>
            </List>
        </PageContainer>
    );
};

export default JobList;
